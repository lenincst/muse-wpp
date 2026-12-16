package relay_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/lecodaro/muse-wpp/relay"
	"github.com/lecodaro/muse-wpp/tunnel"
)

type env struct {
	srv   *httptest.Server
	relay *relay.Relay
}

func newEnv(t *testing.T, cfg relay.Config) *env {
	t.Helper()
	store, _ := relay.OpenStore("")
	if cfg.BasePath == "" {
		cfg.BasePath = "/muse-wpp"
	}
	r := relay.New(cfg, store, nil)
	srv := httptest.NewServer(r.Handler())
	t.Cleanup(srv.Close)
	return &env{srv: srv, relay: r}
}

func (e *env) wsURL() string {
	return "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/muse-wpp/tunnel"
}

// device liga um "celular" falso com o handler informado.
func (e *env) device(t *testing.T, id, secret, key string, h http.Handler) (*tunnel.Client, context.CancelFunc) {
	t.Helper()
	c := &tunnel.Client{URL: e.wsURL(), DeviceID: id, Secret: secret, Version: "test", Handler: h}
	c.SetKeyHash(tunnel.Hash(key))
	ctx, cancel := context.WithCancel(context.Background())
	go c.Run(ctx)
	t.Cleanup(cancel)
	waitFor(t, func() bool { return e.relay.Online(id) })
	return c, cancel
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condição não aconteceu a tempo")
}

func (e *env) call(t *testing.T, id string, hdr map[string]string, body string) (int, map[string]any, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/muse-wpp/mcp/"+id, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return resp.StatusCode, m, resp.Header
}

var echo = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Nao-Repassa", "1")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{
		"path": r.URL.Path, "method": r.Method, "body": string(b), "key": tunnel.KeyFromRequest(r.Header)}})
})

const rpc = `{"jsonrpc":"2.0","id":7,"method":"tools/list"}`

func TestRepasseComChaveCerta(t *testing.T) {
	e := newEnv(t, relay.Config{})
	id, key := tunnel.NewDeviceID(), "mwpp_chave-certa-0123456789"
	e.device(t, id, tunnel.NewSecret(""), key, echo)

	for _, hdr := range []map[string]string{{"X-API-Key": key}, {"Authorization": "Bearer " + key}} {
		st, m, h := e.call(t, id, hdr, rpc)
		if st != 200 {
			t.Fatalf("status %d: %v", st, m)
		}
		res := m["result"].(map[string]any)
		if res["path"] != "/mcp" || res["method"] != "POST" || res["body"] != rpc || res["key"] != key {
			t.Fatalf("repasse errado: %v", res)
		}
		if h.Get("X-Nao-Repassa") != "" {
			t.Fatal("cabeçalho interno vazou")
		}
	}
}

// O Muse usa só o link, com a chave dentro: /mcp/<id>/<chave>.
func TestChaveNoLink(t *testing.T) {
	e := newEnv(t, relay.Config{})
	id, key := tunnel.NewDeviceID(), "mwpp_chave-no-link_0123456789-AZ"
	e.device(t, id, tunnel.NewSecret(""), key, echo)

	st, m, _ := e.call(t, id+"/"+key, nil, rpc)
	if st != 200 {
		t.Fatalf("status %d: %v", st, m)
	}
	if res := m["result"].(map[string]any); res["key"] != key || res["path"] != "/mcp" {
		t.Fatalf("o celular não recebeu a chave do link: %v", res)
	}
	// a chave do link vale mais que um cabeçalho errado
	if st, _, _ := e.call(t, id+"/"+key, map[string]string{"Authorization": "Bearer outra"}, rpc); st != 200 {
		t.Fatalf("com cabeçalho extra: %d", st)
	}
	// link errado: 403 e sem WWW-Authenticate (não pode abrir tela de login no cliente)
	st, m, h := e.call(t, id+"/mwpp_errada", nil, rpc)
	if st != http.StatusForbidden || h.Get("WWW-Authenticate") != "" {
		t.Fatalf("link errado: status %d, WWW-Authenticate %q", st, h.Get("WWW-Authenticate"))
	}
	if !strings.Contains(m["error"].(map[string]any)["message"].(string), "acesso negado") {
		t.Fatalf("erro inesperado: %v", m)
	}
}

func TestChaveErradaNegaAcesso(t *testing.T) {
	e := newEnv(t, relay.Config{})
	id := tunnel.NewDeviceID()
	called := false
	e.device(t, id, tunnel.NewSecret(""), "mwpp_certa-0123456789", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))

	cases := []map[string]string{
		{},
		{"X-API-Key": "mwpp_errada-0123456789"},
		{"Authorization": "Bearer mwpp_errada"},
		{"Authorization": "Basic bXdwcA=="},
	}
	for _, hdr := range cases {
		st, m, _ := e.call(t, id, hdr, rpc)
		if st != http.StatusUnauthorized {
			t.Fatalf("%v: esperado 401, veio %d", hdr, st)
		}
		if m["id"] != float64(7) || !strings.Contains(m["error"].(map[string]any)["message"].(string), "acesso negado") {
			t.Fatalf("erro JSON-RPC inesperado: %v", m)
		}
	}
	// aparelho que não existe responde igual (não revela quais ids existem)
	st, _, _ := e.call(t, tunnel.NewDeviceID(), map[string]string{"X-API-Key": "mwpp_certa-0123456789"}, rpc)
	if st != http.StatusUnauthorized {
		t.Fatalf("aparelho inexistente: esperado 401, veio %d", st)
	}
	if called {
		t.Fatal("requisição sem autorização chegou ao celular")
	}
}

func TestCelularDesligado(t *testing.T) {
	e := newEnv(t, relay.Config{})
	id, key := tunnel.NewDeviceID(), "mwpp_chave-0123456789"
	_, stop := e.device(t, id, tunnel.NewSecret(""), key, echo)
	stop()
	waitFor(t, func() bool { return !e.relay.Online(id) })

	st, m, _ := e.call(t, id, map[string]string{"X-API-Key": key}, rpc)
	if st != http.StatusServiceUnavailable {
		t.Fatalf("esperado 503, veio %d", st)
	}
	msg := m["error"].(map[string]any)["message"].(string)
	if !strings.Contains(msg, "celular desconectado") || m["id"] != float64(7) {
		t.Fatalf("mensagem pouco clara: %v", m)
	}
}

func TestReconexaoAutomatica(t *testing.T) {
	e := newEnv(t, relay.Config{})
	id, key := tunnel.NewDeviceID(), "mwpp_chave-0123456789"
	c, _ := e.device(t, id, tunnel.NewSecret(""), key, echo)
	c.Reconnect() // simula a rede caindo
	// Logo após cair, o relay pode ainda ver a conexão velha por alguns ms;
	// o que importa é que volte a responder sozinho em pouco tempo.
	waitFor(t, func() bool {
		st, _, _ := e.call(t, id, map[string]string{"X-API-Key": key}, rpc)
		return st == 200
	})
}

func TestOutroAparelhoNaoTomaOCadastro(t *testing.T) {
	e := newEnv(t, relay.Config{})
	id, key := tunnel.NewDeviceID(), "mwpp_chave-0123456789"
	e.device(t, id, tunnel.NewSecret(""), key, echo)

	// impostor com o mesmo id e outro segredo
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, e.wsURL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	hello, _ := json.Marshal(tunnel.Frame{T: tunnel.TypeHello, Device: id, Secret: tunnel.NewSecret(""), KeyHash: tunnel.Hash("mwpp_do-impostor")})
	_ = ws.Write(ctx, websocket.MessageText, hello)
	_, b, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var f tunnel.Frame
	_ = json.Unmarshal(b, &f)
	if f.T != tunnel.TypeErr || f.Code != tunnel.ErrCodeBadSecret {
		t.Fatalf("impostor aceito: %+v", f)
	}
	// o dono continua online e a chave do impostor não vale
	if !e.relay.Online(id) {
		t.Fatal("dono foi derrubado")
	}
	if st, _, _ := e.call(t, id, map[string]string{"X-API-Key": "mwpp_do-impostor"}, rpc); st != 401 {
		t.Fatalf("chave do impostor aceita: %d", st)
	}
}

func TestTrocaDeChave(t *testing.T) {
	e := newEnv(t, relay.Config{})
	id, old, nova := tunnel.NewDeviceID(), "mwpp_antiga-0123456789", "mwpp_nova-0123456789"
	c, _ := e.device(t, id, tunnel.NewSecret(""), old, echo)
	c.SetKeyHash(tunnel.Hash(nova))
	waitFor(t, func() bool {
		st, _, _ := e.call(t, id, map[string]string{"X-API-Key": nova}, rpc)
		return st == 200
	})
	if st, _, _ := e.call(t, id, map[string]string{"X-API-Key": old}, rpc); st != 401 {
		t.Fatalf("chave antiga ainda vale: %d", st)
	}
}

func TestLimiteDeRequisicoes(t *testing.T) {
	e := newEnv(t, relay.Config{RatePerMinute: 1, RateBurst: 3})
	id, key := tunnel.NewDeviceID(), "mwpp_chave-0123456789"
	e.device(t, id, tunnel.NewSecret(""), key, echo)
	var last int
	for i := 0; i < 5; i++ {
		last, _, _ = e.call(t, id, map[string]string{"X-API-Key": key}, rpc)
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("esperado 429, veio %d", last)
	}
}

func TestLimiteDeCadastrosPorIP(t *testing.T) {
	e := newEnv(t, relay.Config{RegisterPerHour: 2})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var codes []string
	for i := 0; i < 3; i++ {
		ws, _, err := websocket.Dial(ctx, e.wsURL(), nil)
		if err != nil {
			t.Fatal(err)
		}
		hello, _ := json.Marshal(tunnel.Frame{T: tunnel.TypeHello, Device: tunnel.NewDeviceID(), Secret: tunnel.NewSecret(""), KeyHash: tunnel.Hash("k")})
		_ = ws.Write(ctx, websocket.MessageText, hello)
		_, b, _ := ws.Read(ctx)
		var f tunnel.Frame
		_ = json.Unmarshal(b, &f)
		codes = append(codes, f.T+":"+f.Code)
		ws.CloseNow()
	}
	if codes[0] != "ok:" || codes[1] != "ok:" || codes[2] != "err:"+tunnel.ErrCodeRateLimited {
		t.Fatalf("limite de cadastro não funcionou: %v", codes)
	}
}

func TestPersistenciaDoCadastro(t *testing.T) {
	path := t.TempDir() + "/devices.json"
	s1, _ := relay.OpenStore(path)
	_ = s1.Put("abc", relay.Device{SecretHash: "s", KeyHash: "k"})
	s2, err := relay.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := s2.Get("abc"); !ok || d.KeyHash != "k" {
		t.Fatal("cadastro não persistiu")
	}
}
