// Package relay liga o Muse (nuvem da Meta) aos celulares que rodam o Muse WPP.
//
// Rotas (com BasePath = "/muse-wpp"):
//
//	GET  /muse-wpp/tunnel        WebSocket de saída aberto pelo celular
//	ANY  /muse-wpp/mcp/{id}/{key} endpoint MCP do Muse, com a chave no link (sem cabeçalho e sem login)
//	ANY  /muse-wpp/mcp/{id}      o mesmo, com a chave no cabeçalho X-API-Key ou Bearer
//	GET  /muse-wpp/healthz       saúde do relay
package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/lecodaro/muse-wpp/tunnel"
)

type Config struct {
	BasePath       string        // "/muse-wpp"
	TrustProxy     bool          // confiar em X-Real-IP / X-Forwarded-For (atrás do nginx)
	RequestTimeout time.Duration // tempo máximo esperando o celular (padrão 120s)
	// Limites
	RatePerMinute   float64 // requisições por aparelho (padrão 120)
	RateBurst       float64 // rajada (padrão 40)
	RegisterPerHour float64 // novos aparelhos por IP por hora (padrão 10)
}

type Relay struct {
	cfg   Config
	store *Store
	log   *slog.Logger

	mu     sync.Mutex
	conns  map[string]*deviceConn
	limits map[string]*bucket
	regs   map[string]*bucket
	seq    atomic.Uint64
}

type deviceConn struct {
	ws      *websocket.Conn
	wmu     sync.Mutex
	pmu     sync.Mutex
	pending map[string]chan tunnel.Frame
	closed  chan struct{}
}

func New(cfg Config, store *Store, log *slog.Logger) *Relay {
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = 120 * time.Second
	}
	if cfg.RatePerMinute == 0 {
		cfg.RatePerMinute = 120
	}
	if cfg.RateBurst == 0 {
		cfg.RateBurst = 40
	}
	if cfg.RegisterPerHour == 0 {
		cfg.RegisterPerHour = 10
	}
	cfg.BasePath = strings.TrimRight(cfg.BasePath, "/")
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Relay{cfg: cfg, store: store, log: log, conns: map[string]*deviceConn{}, limits: map[string]*bucket{}, regs: map[string]*bucket{}}
}

func (r *Relay) Handler() http.Handler {
	mux := http.NewServeMux()
	b := r.cfg.BasePath
	mux.HandleFunc("GET "+b+"/tunnel", r.handleTunnel)
	mux.HandleFunc(b+"/mcp/{id}", r.handleMCP)
	mux.HandleFunc(b+"/mcp/{id}/{key}", r.handleMCP)
	mux.HandleFunc("GET "+b+"/healthz", func(w http.ResponseWriter, _ *http.Request) {
		r.mu.Lock()
		online := len(r.conns)
		r.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"ok":true,"online":%d,"devices":%d}`, online, r.store.Count())
	})
	return mux
}

// Online diz se o aparelho está com o túnel aberto.
func (r *Relay) Online(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conns[id] != nil
}

// ---------- túnel (lado do celular) ----------

func (r *Relay) handleTunnel(w http.ResponseWriter, req *http.Request) {
	ws, err := websocket.Accept(w, req, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(tunnel.MaxFrameBytes)
	ctx := req.Context()
	ip := r.clientIP(req)

	hctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	_, b, err := ws.Read(hctx)
	cancel()
	if err != nil {
		ws.CloseNow()
		return
	}
	var hello tunnel.Frame
	if json.Unmarshal(b, &hello) != nil || hello.T != tunnel.TypeHello || !tunnel.ValidDeviceID(hello.Device) ||
		len(hello.Secret) < 32 || len(hello.KeyHash) != 64 {
		r.reject(ctx, ws, tunnel.ErrCodeBadHello, "apresentação inválida")
		return
	}
	id := hello.Device
	now := time.Now()
	dev, known := r.store.Get(id)
	if known {
		if !tunnel.HashEqual(dev.SecretHash, tunnel.Hash(hello.Secret)) {
			r.log.Warn("segredo errado", "device", id, "ip", ip)
			r.reject(ctx, ws, tunnel.ErrCodeBadSecret, "este aparelho não confere com o cadastro; gere um novo cadastro no app")
			return
		}
	} else {
		if !r.allowRegister(ip) {
			r.reject(ctx, ws, tunnel.ErrCodeRateLimited, "muitos cadastros deste endereço; tente mais tarde")
			return
		}
		dev = Device{SecretHash: tunnel.Hash(hello.Secret), Created: now}
		r.log.Info("aparelho novo", "device", id, "ip", ip)
	}
	dev.KeyHash = hello.KeyHash
	dev.LastSeen = now
	dev.Version = hello.Version
	if err := r.store.Put(id, dev); err != nil {
		r.log.Error("gravar cadastro", "err", err)
		r.reject(ctx, ws, "internal", "erro no relay")
		return
	}

	dc := &deviceConn{ws: ws, pending: map[string]chan tunnel.Frame{}, closed: make(chan struct{})}
	r.mu.Lock()
	old := r.conns[id]
	r.conns[id] = dc
	r.mu.Unlock()
	if old != nil {
		old.ws.Close(websocket.StatusPolicyViolation, "substituída por nova conexão")
	}
	if err := dc.write(ctx, tunnel.Frame{T: tunnel.TypeOK}); err != nil {
		r.drop(id, dc)
		return
	}
	r.log.Info("aparelho online", "device", id, "version", hello.Version)

	go func() { // keepalive do lado do relay
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-dc.closed:
				return
			case <-t.C:
				pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				err := ws.Ping(pctx)
				cancel()
				if err != nil {
					ws.Close(websocket.StatusGoingAway, "ping sem resposta")
					return
				}
			}
		}
	}()

	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			break
		}
		var f tunnel.Frame
		if json.Unmarshal(b, &f) != nil || f.T != tunnel.TypeRes {
			continue
		}
		dc.pmu.Lock()
		ch := dc.pending[f.ID]
		delete(dc.pending, f.ID)
		dc.pmu.Unlock()
		if ch != nil {
			ch <- f
		}
	}
	r.drop(id, dc)
	r.log.Info("aparelho offline", "device", id)
}

func (r *Relay) drop(id string, dc *deviceConn) {
	r.mu.Lock()
	if r.conns[id] == dc {
		delete(r.conns, id)
	}
	r.mu.Unlock()
	select {
	case <-dc.closed:
	default:
		close(dc.closed)
	}
	dc.ws.CloseNow()
}

func (r *Relay) reject(ctx context.Context, ws *websocket.Conn, code, msg string) {
	b, _ := json.Marshal(tunnel.Frame{T: tunnel.TypeErr, Code: code, Msg: msg})
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	_ = ws.Write(wctx, websocket.MessageText, b)
	cancel()
	ws.Close(websocket.StatusPolicyViolation, code)
}

func (dc *deviceConn) write(ctx context.Context, f tunnel.Frame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	dc.wmu.Lock()
	defer dc.wmu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	return dc.ws.Write(wctx, websocket.MessageText, b)
}

// ---------- MCP (lado do Muse) ----------

func (r *Relay) handleMCP(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	body, err := io.ReadAll(io.LimitReader(req.Body, tunnel.MaxBodyBytes+1))
	if err != nil {
		jsonRPCError(w, http.StatusBadRequest, nil, -32700, "não consegui ler a requisição")
		return
	}
	if len(body) > tunnel.MaxBodyBytes {
		jsonRPCError(w, http.StatusRequestEntityTooLarge, nil, -32600, "requisição grande demais (máx. 24 MB)")
		return
	}
	rpcID := extractRPCID(body)

	// A chave pode vir no próprio link (/mcp/<id>/<chave>). É o jeito mais simples para o
	// Muse, que assim não pede chave nem login. Ela vira o cabeçalho X-Api-Key para o celular.
	key := req.PathValue("key")
	inPath := key != ""
	if inPath {
		req.Header.Set("X-Api-Key", key)
		req.Header.Del("Authorization")
	} else {
		key = tunnel.KeyFromRequest(req.Header)
	}
	dev, known := r.store.Get(id)
	if key == "" || !known || !tunnel.HashEqual(dev.KeyHash, tunnel.Hash(key)) {
		// mesma resposta para aparelho inexistente e chave errada
		if inPath {
			// 403 sem WWW-Authenticate: não faz o cliente abrir um login (OAuth) que não existe
			jsonRPCError(w, http.StatusForbidden, rpcID, -32001, "acesso negado: este link não vale mais. Copie o prompt de novo no app Muse WPP e cole no Muse")
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="muse-wpp"`)
		jsonRPCError(w, http.StatusUnauthorized, rpcID, -32001, "acesso negado: chave inválida. Copie o prompt de novo no app Muse WPP e cole no Muse")
		return
	}
	if !r.allowRequest(id) {
		w.Header().Set("Retry-After", "10")
		jsonRPCError(w, http.StatusTooManyRequests, rpcID, -32002, "muitas requisições seguidas; aguarde alguns segundos")
		return
	}
	r.mu.Lock()
	dc := r.conns[id]
	r.mu.Unlock()
	if dc == nil {
		jsonRPCError(w, http.StatusServiceUnavailable, rpcID, -32003,
			"celular desconectado: o celular com o app Muse WPP está desligado ou sem internet. Ligue o celular e confira a internet")
		return
	}

	fid := strconv.FormatUint(r.seq.Add(1), 36)
	ch := make(chan tunnel.Frame, 1)
	dc.pmu.Lock()
	dc.pending[fid] = ch
	dc.pmu.Unlock()
	defer func() {
		dc.pmu.Lock()
		delete(dc.pending, fid)
		dc.pmu.Unlock()
	}()
	err = dc.write(req.Context(), tunnel.Frame{
		T: tunnel.TypeReq, ID: fid, Method: req.Method, Path: "/mcp",
		Header: tunnel.PickHeaders(req.Header, tunnel.ForwardRequestHeaders), Body: body,
	})
	if err != nil {
		jsonRPCError(w, http.StatusServiceUnavailable, rpcID, -32003, "celular desconectado (a ligação caiu agora); tente de novo em instantes")
		return
	}
	select {
	case f := <-ch:
		for k, v := range f.Header {
			w.Header().Set(k, v)
		}
		if f.Status == 0 {
			f.Status = http.StatusOK
		}
		w.WriteHeader(f.Status)
		_, _ = w.Write(f.Body)
	case <-dc.closed:
		jsonRPCError(w, http.StatusServiceUnavailable, rpcID, -32003, "celular desconectado durante a requisição; tente de novo")
	case <-time.After(r.cfg.RequestTimeout):
		jsonRPCError(w, http.StatusGatewayTimeout, rpcID, -32004, "o celular demorou demais para responder")
	case <-req.Context().Done():
	}
}

func jsonRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func extractRPCID(body []byte) json.RawMessage {
	var m struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(body, &m) == nil {
		return m.ID
	}
	return nil
}

// ---------- limites ----------

type bucket struct {
	tokens float64
	last   time.Time
}

func take(m map[string]*bucket, key string, perSec, burst float64) bool {
	now := time.Now()
	b := m[key]
	if b == nil {
		b = &bucket{tokens: burst, last: now}
		m[key] = b
	}
	b.tokens = min(burst, b.tokens+now.Sub(b.last).Seconds()*perSec)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (r *Relay) allowRequest(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return take(r.limits, id, r.cfg.RatePerMinute/60, r.cfg.RateBurst)
}

func (r *Relay) allowRegister(ip string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return take(r.regs, ip, r.cfg.RegisterPerHour/3600, r.cfg.RegisterPerHour)
}

func (r *Relay) clientIP(req *http.Request) string {
	if r.cfg.TrustProxy {
		if ip := req.Header.Get("X-Real-Ip"); ip != "" {
			return ip
		}
		if xff := req.Header.Get("X-Forwarded-For"); xff != "" {
			return strings.TrimSpace(strings.Split(xff, ",")[0])
		}
	}
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}
