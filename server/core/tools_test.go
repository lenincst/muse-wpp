package core_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lecodaro/muse-wpp/relay"
	"github.com/lecodaro/muse-wpp/server/core"
	"github.com/lecodaro/muse-wpp/tunnel"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeWA simula o WhatsApp.
type fakeWA struct {
	mu        sync.Mutex
	connected bool
	phone     string
	numbers   map[string]string // dígitos -> jid
	contacts  []core.Contact
	sent      []sent
	read      []string
}

type sent struct {
	JID, Text, Mime, Caption, File string
	Size                           int
}

func (f *fakeWA) Status() core.WAStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	phone := f.phone
	if phone == "" {
		phone = "+5511900000000"
	}
	st := core.WAStatus{State: "disconnected", Connected: f.connected, LoggedIn: true, Phone: phone}
	if f.connected {
		st.State = "connected"
	}
	return st
}

func (f *fakeWA) LookupPhone(_ context.Context, d string) (string, bool, error) {
	if !f.Status().Connected {
		return "", false, core.ErrNotConnected
	}
	j, ok := f.numbers[d]
	return j, ok, nil
}

func (f *fakeWA) SendText(_ context.Context, jid, text, _ string) (string, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sent{JID: jid, Text: text})
	return "MSG" + string(rune('A'+len(f.sent))), time.Now().Unix(), nil
}

func (f *fakeWA) SendMedia(_ context.Context, jid string, data []byte, mime, caption, file string) (string, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sent{JID: jid, Mime: mime, Caption: caption, File: file, Size: len(data)})
	return "MEDIA1", time.Now().Unix(), nil
}

func (f *fakeWA) Contacts(context.Context) ([]core.Contact, error) { return f.contacts, nil }

func (f *fakeWA) MarkRead(_ context.Context, chat string, _ []core.StoredMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.read = append(f.read, chat)
	return nil
}

const apiKey = "mwpp_teste-0123456789abcdef"

type harness struct {
	wa      *fakeWA
	store   *core.MsgStore
	session *mcp.ClientSession
	url     string
}

func newFake() *fakeWA {
	return &fakeWA{connected: true, numbers: map[string]string{"5511988887777": "5511988887777@s.whatsapp.net"},
		contacts: []core.Contact{{JID: "5511988887777@s.whatsapp.net", Name: "Maria Silva", Phone: "5511988887777"},
			{JID: "5521977776666@s.whatsapp.net", Name: "João Souza", Phone: "5521977776666"}}}
}

func newStore(t *testing.T) *core.MsgStore {
	ms, err := core.OpenMsgStore(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ms.Close() })
	return ms
}

// newHarness monta o caminho real: cliente MCP -> relay -> túnel -> celular (com WhatsApp falso).
func newHarness(t *testing.T) *harness {
	t.Helper()
	ms := newStore(t)
	wa := newFake()
	h := newHarnessWith(t, core.Single(wa, ms))
	h.wa, h.store = wa, ms
	return h
}

func newHarnessWith(t *testing.T, accounts func() []*core.Account) *harness {
	t.Helper()
	srv := core.NewMCPServer(&core.Tools{Accounts: accounts}, "test")
	h := core.KeyAuth(func() string { return apiKey }, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))

	rs, _ := relay.OpenStore("")
	r := relay.New(relay.Config{BasePath: "/muse-wpp"}, rs, nil)
	hs := httptest.NewServer(r.Handler())
	t.Cleanup(hs.Close)
	id := tunnel.NewDeviceID()
	tc := &tunnel.Client{URL: "ws" + strings.TrimPrefix(hs.URL, "http") + "/muse-wpp/tunnel", DeviceID: id, Secret: tunnel.NewSecret(""), Handler: h}
	tc.SetKeyHash(tunnel.Hash(apiKey))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go tc.Run(ctx)
	for i := 0; i < 250 && !r.Online(id); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	// como o Muse usa: só o link, com a chave dentro, sem cabeçalho
	url := hs.URL + "/muse-wpp/mcp/" + id + "/" + apiKey
	client := mcp.NewClient(&mcp.Implementation{Name: "muse-teste", Version: "1"}, nil)
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url}, nil)
	if err != nil {
		t.Fatalf("conectar MCP pelo relay: %v", err)
	}
	t.Cleanup(func() { sess.Close() })
	return &harness{session: sess, url: url}
}

func (h *harness) call(t *testing.T, name string, args map[string]any) (map[string]any, string, bool) {
	t.Helper()
	res, err := h.session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var text string
	if len(res.Content) > 0 {
		if tc, ok := res.Content[0].(*mcp.TextContent); ok {
			text = tc.Text
		}
	}
	var out map[string]any
	if res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(b, &out)
	}
	return out, text, res.IsError
}

func seed(t *testing.T, ms *core.MsgStore) {
	ctx := context.Background()
	now := time.Now().Unix()
	msgs := []core.StoredMessage{
		{Chat: "5511988887777@s.whatsapp.net", ID: "a1", Sender: "5511988887777@s.whatsapp.net", SenderName: "Maria", Timestamp: now - 300, Kind: "text", Text: "Oi! Tudo bem?"},
		{Chat: "5511988887777@s.whatsapp.net", ID: "a2", FromMe: true, Timestamp: now - 200, Kind: "text", Text: "Tudo ótimo"},
		{Chat: "5511988887777@s.whatsapp.net", ID: "a3", Sender: "5511988887777@s.whatsapp.net", Timestamp: now - 100, Kind: "text", Text: "Amanhã às 10h?"},
		{Chat: "120363000000000000@g.us", ID: "g1", Sender: "5521977776666@s.whatsapp.net", SenderName: "João", Timestamp: now - 50, Kind: "image", Text: "[imagem] foto da obra"},
	}
	for _, m := range msgs {
		if err := ms.SaveMessage(ctx, m, true); err != nil {
			t.Fatal(err)
		}
	}
	_ = ms.SetChatName(ctx, "120363000000000000@g.us", "Equipe Obra")
}

func TestListaFerramentas(t *testing.T) {
	h := newHarness(t)
	res, err := h.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tool := range res.Tools {
		got[tool.Name] = true
	}
	for _, want := range []string{"whatsapp_status", "list_chats", "read_messages", "send_text", "send_media", "search_contacts", "mark_as_read"} {
		if !got[want] {
			t.Errorf("falta a ferramenta %s", want)
		}
	}
}

func TestListarELerConversas(t *testing.T) {
	h := newHarness(t)
	seed(t, h.store)

	out, _, isErr := h.call(t, "list_chats", map[string]any{})
	if isErr {
		t.Fatal("list_chats falhou")
	}
	chats := out["chats"].([]any)
	if len(chats) != 2 {
		t.Fatalf("esperado 2 conversas, veio %d", len(chats))
	}
	first := chats[0].(map[string]any)
	if first["name"] != "Equipe Obra" || first["is_group"] != true {
		t.Fatalf("conversa mais recente errada: %v", first)
	}
	second := chats[1].(map[string]any)
	if second["name"] != "Maria Silva" || second["unread"] != float64(1) {
		t.Fatalf("nome do contato/não lidas errados: %v", second)
	}

	// ler por nome do contato, marcando como lida
	out, _, isErr = h.call(t, "read_messages", map[string]any{"chat": "maria", "mark_as_read": true})
	if isErr {
		t.Fatal("read_messages falhou")
	}
	msgs := out["messages"].([]any)
	if len(msgs) != 3 || msgs[0].(map[string]any)["text"] != "Oi! Tudo bem?" || msgs[2].(map[string]any)["text"] != "Amanhã às 10h?" {
		t.Fatalf("mensagens fora de ordem: %v", msgs)
	}
	if len(h.wa.read) != 1 {
		t.Fatal("não marcou como lida no WhatsApp")
	}
	out, _, _ = h.call(t, "list_chats", map[string]any{"unread_only": true})
	if n := len(out["chats"].([]any)); n != 1 {
		t.Fatalf("depois de ler, esperado 1 conversa não lida, veio %d", n)
	}
}

func TestEnviarTexto(t *testing.T) {
	h := newHarness(t)
	out, text, isErr := h.call(t, "send_text", map[string]any{"to": "+55 (11) 98888-7777", "text": "Confirmado!"})
	if isErr {
		t.Fatalf("send_text falhou: %s", text)
	}
	if out["ok"] != true || out["to"] != "5511988887777@s.whatsapp.net" {
		t.Fatalf("resposta errada: %v", out)
	}
	if len(h.wa.sent) != 1 || h.wa.sent[0].Text != "Confirmado!" {
		t.Fatalf("não enviou: %+v", h.wa.sent)
	}
	// a mensagem enviada aparece na leitura
	out, _, _ = h.call(t, "read_messages", map[string]any{"chat": "5511988887777@s.whatsapp.net"})
	if msgs := out["messages"].([]any); len(msgs) != 1 || msgs[0].(map[string]any)["from_me"] != true {
		t.Fatalf("mensagem enviada não foi salva: %v", msgs)
	}
}

func TestEnviarParaNumeroSemWhatsApp(t *testing.T) {
	h := newHarness(t)
	_, text, isErr := h.call(t, "send_text", map[string]any{"to": "5511900001111", "text": "oi"})
	if !isErr || !strings.Contains(text, "não tem WhatsApp") {
		t.Fatalf("esperado erro claro, veio %q", text)
	}
	if len(h.wa.sent) != 0 {
		t.Fatal("enviou mesmo assim")
	}
}

func TestEnviarComWhatsAppDesconectado(t *testing.T) {
	h := newHarness(t)
	h.wa.connected = false
	_, text, isErr := h.call(t, "send_text", map[string]any{"to": "Maria Silva", "text": "oi"})
	if !isErr || !strings.Contains(text, "não está conectado") {
		t.Fatalf("esperado erro de desconectado, veio %q", text)
	}
}

func TestEnviarMidiaBase64(t *testing.T) {
	h := newHarness(t)
	png := []byte("\x89PNG\r\n\x1a\n0000000000000000")
	out, text, isErr := h.call(t, "send_media", map[string]any{
		"to": "João Souza", "base64_data": base64.StdEncoding.EncodeToString(png), "caption": "planta"})
	if isErr {
		t.Fatalf("send_media falhou: %s", text)
	}
	if out["to"] != "5521977776666@s.whatsapp.net" || h.wa.sent[0].Mime != "image/png" || h.wa.sent[0].Size != len(png) {
		t.Fatalf("mídia errada: %v %+v", out, h.wa.sent)
	}
}

func TestEnviarMidiaPorLink(t *testing.T) {
	h := newHarness(t)
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.4 teste"))
	}))
	defer files.Close()
	_, text, isErr := h.call(t, "send_media", map[string]any{"to": "5511988887777", "url": files.URL + "/orcamento.pdf", "filename": "orcamento.pdf"})
	if isErr {
		t.Fatalf("send_media por link falhou: %s", text)
	}
	if h.wa.sent[0].Mime != "application/pdf" || h.wa.sent[0].File != "orcamento.pdf" {
		t.Fatalf("documento errado: %+v", h.wa.sent[0])
	}
}

func TestBuscarContatos(t *testing.T) {
	h := newHarness(t)
	seed(t, h.store)
	out, _, _ := h.call(t, "search_contacts", map[string]any{"query": "jo"})
	cs := out["contacts"].([]any)
	if len(cs) != 1 || cs[0].(map[string]any)["name"] != "João Souza" {
		t.Fatalf("busca por nome: %v", cs)
	}
	out, _, _ = h.call(t, "search_contacts", map[string]any{"query": "obra"})
	if cs := out["contacts"].([]any); len(cs) != 1 || cs[0].(map[string]any)["jid"] != "120363000000000000@g.us" {
		t.Fatalf("busca de grupo: %v", cs)
	}
	out, _, _ = h.call(t, "search_contacts", map[string]any{"query": "98888"})
	if cs := out["contacts"].([]any); len(cs) != 1 {
		t.Fatalf("busca por número: %v", cs)
	}
}

func TestNomeAmbiguo(t *testing.T) {
	h := newHarness(t)
	h.wa.contacts = append(h.wa.contacts, core.Contact{JID: "5511911112222@s.whatsapp.net", Name: "Maria Souza"})
	_, text, isErr := h.call(t, "send_text", map[string]any{"to": "Maria", "text": "oi"})
	if !isErr || !strings.Contains(text, "mais de uma") {
		t.Fatalf("esperado aviso de ambiguidade, veio %q", text)
	}
}

func TestStatus(t *testing.T) {
	h := newHarness(t)
	out, _, _ := h.call(t, "whatsapp_status", nil)
	if n := out["numeros"].([]any); len(n) != 1 || n[0].(map[string]any)["conectado"] != true {
		t.Fatalf("status: %v", out)
	}
}

func TestCelularRecusaChaveErradaMesmoSemRelay(t *testing.T) {
	called := false
	h := core.KeyAuth(func() string { return apiKey }, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	for _, k := range []string{"", "mwpp_outra"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/mcp", nil)
		if k != "" {
			req.Header.Set("X-API-Key", k)
		}
		h.ServeHTTP(rec, req)
		if rec.Code != 403 || called {
			t.Fatalf("chave %q passou", k)
		}
	}
}

// Dois números no mesmo celular, um link só.
func TestDoisNumeros(t *testing.T) {
	ctx := context.Background()
	waA, waB := newFake(), newFake()
	waA.phone, waB.phone = "+5511911110000", "+5521922220000"
	msA, msB := newStore(t), newStore(t)
	accs := []*core.Account{{ID: "a", WA: waA, Store: msA}, {ID: "b", WA: waB, Store: msB}}
	h := newHarnessWith(t, func() []*core.Account { return accs })
	now := time.Now().Unix()
	_ = msA.SaveMessage(ctx, core.StoredMessage{Chat: "5511988887777@s.whatsapp.net", ID: "x1", Timestamp: now - 10, Kind: "text", Text: "do A"}, true)
	_ = msB.SaveMessage(ctx, core.StoredMessage{Chat: "5521977776666@s.whatsapp.net", ID: "y1", Timestamp: now - 5, Kind: "text", Text: "do B"}, true)

	out, _, _ := h.call(t, "whatsapp_status", nil)
	if n := out["numeros"].([]any); len(n) != 2 {
		t.Fatalf("status deveria listar 2 números: %v", out)
	}
	// a lista junta os dois, mais recente primeiro, dizendo de qual número é
	out, _, _ = h.call(t, "list_chats", nil)
	chats := out["chats"].([]any)
	if len(chats) != 2 || chats[0].(map[string]any)["numero"] != "+5521922220000" || chats[1].(map[string]any)["numero"] != "+5511911110000" {
		t.Fatalf("lista dos dois números: %v", chats)
	}
	out, _, _ = h.call(t, "list_chats", map[string]any{"numero": "1911110000"})
	if n := len(out["chats"].([]any)); n != 1 {
		t.Fatalf("filtro por número: %d", n)
	}
	// ler sem dizer o número acha a conversa no número certo
	out, text, isErr := h.call(t, "read_messages", map[string]any{"chat": "João Souza"})
	if isErr || out["numero"] != "+5521922220000" {
		t.Fatalf("leitura sem número: %v %s", out, text)
	}
	// enviar sem dizer o número: erro claro, nada enviado
	_, text, isErr = h.call(t, "send_text", map[string]any{"to": "5511988887777", "text": "oi"})
	if !isErr || !strings.Contains(text, "numero") || len(waA.sent)+len(waB.sent) != 0 {
		t.Fatalf("esperado pedido para escolher o número, veio %q", text)
	}
	// com o número, sai pelo certo
	out, text, isErr = h.call(t, "send_text", map[string]any{"numero": "+55 21 92222-0000", "to": "5511988887777", "text": "oi"})
	if isErr || len(waB.sent) != 1 || len(waA.sent) != 0 || out["numero"] != "+5521922220000" {
		t.Fatalf("envio pelo número B: %v %s", out, text)
	}
	_, text, isErr = h.call(t, "send_text", map[string]any{"numero": "+55 31 90000-0000", "to": "5511988887777", "text": "oi"})
	if !isErr || !strings.Contains(text, "não está conectado") {
		t.Fatalf("número inexistente: %q", text)
	}
}

func TestSemNumeroConectado(t *testing.T) {
	h := newHarnessWith(t, func() []*core.Account { return nil })
	_, text, isErr := h.call(t, "list_chats", nil)
	if !isErr || !strings.Contains(text, "Adicionar número") {
		t.Fatalf("esperado aviso para conectar um número, veio %q", text)
	}
}

var _ = errors.New
