package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lecodaro/muse-wpp/tunnel"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Config fica em <dataDir>/config.json, só no celular.
type Config struct {
	DeviceID     string       `json:"device_id"`
	APIKey       string       `json:"api_key"`
	DeviceSecret string       `json:"device_secret"`
	Accounts     []AccountCfg `json:"accounts,omitempty"`
}

// AccountCfg é um número de WhatsApp. Os arquivos ficam em <dataDir>/contas/<id>/.
type AccountCfg struct {
	ID    string `json:"id"`
	Phone string `json:"phone,omitempty"` // só dígitos; guardado para mostrar mesmo se a sessão cair
}

type Options struct {
	DataDir    string
	RelayURL   string // wss://lecodaro.com/muse-wpp/tunnel
	PublicBase string // https://lecodaro.com/muse-wpp/mcp/
	Version    string
	OnStatus   func(Status)
	OnLog      func(string)
}

// AccountStatus é um número na tela do app.
type AccountStatus struct {
	ID        string `json:"id"`
	Phone     string `json:"phone"`
	PushName  string `json:"push_name,omitempty"`
	State     string `json:"state"`
	Connected bool   `json:"connected"`
	LoggedIn  bool   `json:"logged_in"`
}

type Status struct {
	Accounts    []AccountStatus `json:"accounts"`
	Pairing     bool            `json:"pairing"`
	Server      bool            `json:"server"`
	Relay       bool            `json:"relay"`
	RelayDetail string          `json:"relay_detail,omitempty"`
	MCPURL      string          `json:"mcp_url"` // link completo, já com a chave
	APIKey      string          `json:"api_key"`
	DeviceID    string          `json:"device_id"`
	Version     string          `json:"version"`
}

type engAccount struct {
	id    string
	dir   string
	wa    *WA
	store *MsgStore
	acc   *Account
}

type Engine struct {
	opt         Options
	ctx         context.Context
	cfgMu       sync.Mutex
	cfg         Config
	accMu       sync.Mutex
	accs        []*engAccount
	tun         *tunnel.Client
	cancel      context.CancelFunc
	logs        *ring
	relayDetail string
	started     bool
}

func Start(opt Options) (*Engine, error) {
	if opt.DataDir == "" || opt.RelayURL == "" || opt.PublicBase == "" {
		return nil, errors.New("opções incompletas")
	}
	if err := os.MkdirAll(opt.DataDir, 0o700); err != nil {
		return nil, err
	}
	e := &Engine{opt: opt, logs: newRing(300)}
	cfg, err := loadOrCreateConfig(e.cfgPath())
	if err != nil {
		return nil, fmt.Errorf("configuração: %w", err)
	}
	if err := migrateSingleAccount(opt.DataDir, &cfg); err != nil {
		return nil, fmt.Errorf("migrar dados antigos: %w", err)
	}
	if err := saveConfig(e.cfgPath(), cfg); err != nil {
		return nil, err
	}
	e.cfg = cfg

	ctx, cancel := context.WithCancel(context.Background())
	e.ctx, e.cancel = ctx, cancel
	for _, ac := range cfg.Accounts {
		ea, err := e.openAccount(ac.ID)
		if err != nil {
			e.logf("não consegui abrir o número %s: %v", maskDigits(ac.Phone), err)
			continue
		}
		e.accs = append(e.accs, ea)
	}

	srv := NewMCPServer(&Tools{Accounts: e.accounts, Logf: e.logf}, opt.Version)
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})

	e.tun = &tunnel.Client{
		URL: opt.RelayURL, DeviceID: cfg.DeviceID, Secret: cfg.DeviceSecret, Version: opt.Version,
		Handler: e.authMiddleware(mcpHandler), Logf: e.logf,
		OnState: func(online bool, detail string) {
			e.cfgMu.Lock()
			e.relayDetail = detail
			e.cfgMu.Unlock()
			e.notify()
		},
	}
	e.tun.SetKeyHash(tunnel.Hash(cfg.APIKey))
	go e.tun.Run(ctx)
	go e.housekeeping(ctx)

	for _, ea := range e.snapshot() {
		if err := ea.wa.Start(); err != nil {
			e.logf("WhatsApp %s ainda não conectou: %v (vai tentar de novo sozinho)", ea.label(), err)
		}
	}
	e.cfgMu.Lock()
	e.started = true
	e.cfgMu.Unlock()
	e.logf("servidor iniciado (versão %s, %d número(s))", opt.Version, len(e.accs))
	e.notify()
	return e, nil
}

func (e *Engine) cfgPath() string { return filepath.Join(e.opt.DataDir, "config.json") }

func (e *Engine) openAccount(id string) (*engAccount, error) {
	dir := filepath.Join(e.opt.DataDir, "contas", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	ms, err := OpenMsgStore(filepath.Join(dir, "messages.db"))
	if err != nil {
		return nil, err
	}
	ea := &engAccount{id: id, dir: dir, store: ms}
	logf := func(format string, args ...any) { e.logf(ea.label()+" "+format, args...) }
	ea.wa, err = NewWA(e.ctx, dir, ms, logf, e.notify)
	if err != nil {
		ms.Close()
		return nil, err
	}
	ea.acc = &Account{ID: id, WA: ea.wa, Store: ms}
	return ea, nil
}

func (ea *engAccount) label() string {
	if ea.wa == nil {
		return "[novo]"
	}
	if p := digits(ea.wa.Status().Phone); p != "" {
		return "[" + maskDigits(p) + "]"
	}
	return "[novo]"
}

func (e *Engine) snapshot() []*engAccount {
	e.accMu.Lock()
	defer e.accMu.Unlock()
	return append([]*engAccount(nil), e.accs...)
}

func (e *Engine) accounts() []*Account {
	var out []*Account
	for _, ea := range e.snapshot() {
		out = append(out, ea.acc)
	}
	return out
}

func (e *Engine) authMiddleware(next http.Handler) http.Handler {
	return KeyAuth(func() string {
		e.cfgMu.Lock()
		defer e.cfgMu.Unlock()
		return e.cfg.APIKey
	}, next)
}

// KeyAuth confere a chave também no celular (defesa em profundidade).
func KeyAuth(key func() string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !tunnel.HashEqual(tunnel.Hash(key()), tunnel.Hash(tunnel.KeyFromRequest(r.Header))) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32001,"message":"acesso negado: link inválido"}}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (e *Engine) housekeeping(ctx context.Context) {
	t := time.NewTicker(6 * time.Hour)
	defer t.Stop()
	for {
		for _, ea := range e.snapshot() {
			if n, err := ea.store.Prune(ctx, 90*24*time.Hour); err == nil && n > 0 {
				e.logf("%s limpeza: %d mensagens antigas apagadas", ea.label(), n)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (e *Engine) Stop() {
	e.cancel()
	for _, ea := range e.snapshot() {
		ea.wa.Stop()
		ea.store.Close()
	}
}

// Pair gera o código para conectar um número. Usa um espaço livre (sem sessão)
// ou cria um número novo na lista.
func (e *Engine) Pair(phone string) (string, error) {
	d := digits(phone)
	if len(d) < 10 || len(d) > 15 {
		return "", errors.New("número inválido: use DDI + DDD + número, ex.: +55 11 99999-9999")
	}
	ea, err := e.slotFor(d)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	code, err := ea.wa.Pair(ctx, d)
	if err != nil {
		e.logf("pareamento: %v", err)
	}
	e.notify()
	return code, err
}

func (e *Engine) slotFor(d string) (*engAccount, error) {
	e.accMu.Lock()
	defer e.accMu.Unlock()
	var free *engAccount
	for _, ea := range e.accs {
		st := ea.wa.Status()
		p := digits(st.Phone)
		if p == d && ea.wa.client().Store.ID != nil {
			return nil, errors.New("esse número já está conectado neste app")
		}
		if ea.wa.client().Store.ID == nil {
			cp := e.cfgPhone(ea.id)
			if cp == d {
				free = ea // mesmo número que caiu: reaproveita
			} else if cp == "" && free == nil {
				free = ea
			}
		}
	}
	if free != nil {
		return free, nil
	}
	id := newAccountID()
	ea, err := e.openAccount(id)
	if err != nil {
		return nil, err
	}
	e.accs = append(e.accs, ea)
	e.cfgMu.Lock()
	e.cfg.Accounts = append(e.cfg.Accounts, AccountCfg{ID: id})
	cfg := e.cfg
	e.cfgMu.Unlock()
	return ea, saveConfig(e.cfgPath(), cfg)
}

func (e *Engine) cfgPhone(id string) string {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	for _, a := range e.cfg.Accounts {
		if a.ID == id {
			return a.Phone
		}
	}
	return ""
}

// RemoveAccount desconecta o número do WhatsApp e apaga a sessão e o histórico dele.
func (e *Engine) RemoveAccount(id string) error {
	e.accMu.Lock()
	var ea *engAccount
	for i, a := range e.accs {
		if a.id == id {
			ea = a
			e.accs = append(e.accs[:i], e.accs[i+1:]...)
			break
		}
	}
	e.accMu.Unlock()
	if ea == nil {
		return errors.New("número não encontrado")
	}
	label := ea.label()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = ea.wa.Logout(ctx)
	ea.wa.Stop()
	ea.store.Close()
	_ = os.RemoveAll(ea.dir)

	e.cfgMu.Lock()
	var keep []AccountCfg
	for _, a := range e.cfg.Accounts {
		if a.ID != id {
			keep = append(keep, a)
		}
	}
	e.cfg.Accounts = keep
	cfg := e.cfg
	e.cfgMu.Unlock()
	e.logf("%s número removido do app", label)
	e.notify()
	return saveConfig(e.cfgPath(), cfg)
}

// RegenerateKey troca a chave (e portanto o link do Muse); o link antigo para na hora.
func (e *Engine) RegenerateKey() error {
	e.cfgMu.Lock()
	e.cfg.APIKey = tunnel.NewSecret("mwpp_")
	cfg := e.cfg
	e.cfgMu.Unlock()
	if err := saveConfig(e.cfgPath(), cfg); err != nil {
		return err
	}
	e.tun.SetKeyHash(tunnel.Hash(cfg.APIKey))
	e.logf("link novo gerado; o link antigo parou de funcionar. Cole o prompt novo no Muse")
	e.notify()
	return nil
}

func (e *Engine) Reconnect() {
	e.tun.Reconnect()
	for _, ea := range e.snapshot() {
		if cli := ea.wa.client(); cli.Store.ID != nil && !cli.IsConnected() {
			go func() { _ = cli.Connect() }()
		}
	}
}

func (e *Engine) Status() Status {
	e.cfgMu.Lock()
	cfg := e.cfg
	detail := e.relayDetail
	e.cfgMu.Unlock()
	phones := map[string]string{}
	for _, a := range cfg.Accounts {
		phones[a.ID] = a.Phone
	}
	st := Status{
		Accounts:    []AccountStatus{},
		Server:      true,
		Relay:       e.tun.Online(),
		RelayDetail: detail,
		MCPURL:      strings.TrimRight(e.opt.PublicBase, "/") + "/" + cfg.DeviceID + "/" + cfg.APIKey,
		APIKey:      cfg.APIKey,
		DeviceID:    cfg.DeviceID,
		Version:     e.opt.Version,
	}
	for _, ea := range e.snapshot() {
		ws := ea.wa.Status()
		if ws.State == "pairing" {
			st.Pairing = true
		}
		p := digits(ws.Phone)
		if p == "" {
			p = phones[ea.id]
		}
		if p == "" {
			continue // espaço ainda sem número
		}
		st.Accounts = append(st.Accounts, AccountStatus{ID: ea.id, Phone: "+" + p, PushName: ws.PushName,
			State: ws.State, Connected: ws.Connected, LoggedIn: ws.LoggedIn})
	}
	return st
}

func (e *Engine) StatusJSON() string {
	b, _ := json.Marshal(e.Status())
	return string(b)
}

func (e *Engine) Logs() string { return e.logs.String() }

func (e *Engine) notify() {
	e.cfgMu.Lock()
	ready := e.started
	e.cfgMu.Unlock()
	if !ready {
		return
	}
	e.syncPhones()
	if e.opt.OnStatus != nil {
		e.opt.OnStatus(e.Status())
	}
}

// syncPhones guarda o número de cada conta depois do pareamento.
func (e *Engine) syncPhones() {
	changed := false
	cur := map[string]string{}
	for _, ea := range e.snapshot() {
		if p := digits(ea.wa.Status().Phone); p != "" {
			cur[ea.id] = p
		}
	}
	e.cfgMu.Lock()
	for i, a := range e.cfg.Accounts {
		if p := cur[a.ID]; p != "" && p != a.Phone {
			e.cfg.Accounts[i].Phone = p
			changed = true
		}
	}
	cfg := e.cfg
	e.cfgMu.Unlock()
	if changed {
		if err := saveConfig(e.cfgPath(), cfg); err != nil {
			e.logf("salvar configuração: %v", err)
		}
	}
}

func (e *Engine) logf(format string, args ...any) {
	line := time.Now().Format("02/01 15:04:05") + "  " + fmt.Sprintf(format, args...)
	e.logs.Add(line)
	fmt.Fprintln(os.Stderr, line) // no Android vai para o logcat (tag GoLog)
	if e.opt.OnLog != nil {
		e.opt.OnLog(line)
	}
}

// ---------- config ----------

func newAccountID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "n" + hex.EncodeToString(b)
}

// migrateSingleAccount move a sessão da versão 1.0 (um número só, arquivos na
// raiz) para contas/a1/, sem perder o pareamento.
func migrateSingleAccount(dir string, cfg *Config) error {
	if len(cfg.Accounts) > 0 {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, "wa.db")); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	dst := filepath.Join(dir, "contas", "a1")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	for _, base := range []string{"wa.db", "messages.db"} {
		for _, suf := range []string{"", "-wal", "-shm"} {
			src := filepath.Join(dir, base+suf)
			if _, err := os.Stat(src); err == nil {
				if err := os.Rename(src, filepath.Join(dst, base+suf)); err != nil {
					return err
				}
			}
		}
	}
	cfg.Accounts = []AccountCfg{{ID: "a1"}}
	return nil
}

func loadOrCreateConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(b, &c); err != nil {
			return c, err
		}
		if tunnel.ValidDeviceID(c.DeviceID) && c.APIKey != "" && c.DeviceSecret != "" {
			return c, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return c, err
	}
	c = Config{DeviceID: tunnel.NewDeviceID(), APIKey: tunnel.NewSecret("mwpp_"), DeviceSecret: tunnel.NewSecret("")}
	return c, saveConfig(path, c)
}

func saveConfig(path string, c Config) error {
	b, err := json.MarshalIndent(c, "", " ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---------- log em memória ----------

type ring struct {
	mu    sync.Mutex
	lines []string
	max   int
}

func newRing(n int) *ring { return &ring{max: n} }

func (r *ring) Add(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, s)
	if len(r.lines) > r.max {
		r.lines = r.lines[len(r.lines)-r.max:]
	}
}

func (r *ring) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.lines, "\n")
}
