package core

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Messenger é o que as ferramentas precisam do WhatsApp. A implementação real
// usa o whatsmeow (wa.go); nos testes ela é simulada.
type Messenger interface {
	Status() WAStatus
	// LookupPhone confere se o número tem WhatsApp e devolve o JID certo.
	LookupPhone(ctx context.Context, phoneDigits string) (jid string, ok bool, err error)
	SendText(ctx context.Context, jid, text, replyToID string) (id string, ts int64, err error)
	SendMedia(ctx context.Context, jid string, data []byte, mimeType, caption, filename string) (id string, ts int64, err error)
	Contacts(ctx context.Context) ([]Contact, error)
	MarkRead(ctx context.Context, chat string, msgs []StoredMessage) error
}

type WAStatus struct {
	State     string `json:"state"` // connected | connecting | disconnected | logged_out | not_paired | pairing
	Phone     string `json:"phone,omitempty"`
	PushName  string `json:"push_name,omitempty"`
	LoggedIn  bool   `json:"logged_in"`
	Connected bool   `json:"connected"`
}

type Contact struct {
	JID    string `json:"jid"`
	Name   string `json:"name"`
	Phone  string `json:"phone,omitempty"`
	Numero string `json:"numero,omitempty"` // em qual dos seus números o contato aparece
}

var (
	ErrNotConnected = errors.New("o WhatsApp desse número não está conectado agora no celular; peça para a pessoa abrir o app Muse WPP e conferir")
	ErrNoAccount    = errors.New("nenhum WhatsApp conectado ainda; peça para a pessoa abrir o app Muse WPP e tocar em \"Adicionar número\"")
)

// ---------- entradas e saídas das ferramentas ----------

type statusIn struct{}
type numeroStatus struct {
	Numero    string `json:"numero"`
	Nome      string `json:"nome,omitempty"`
	Conectado bool   `json:"conectado"`
	Estado    string `json:"estado"`
}
type statusOut struct {
	Numeros []numeroStatus `json:"numeros"`
	Time    string         `json:"phone_time"`
	Dica    string         `json:"dica,omitempty"`
}

type listChatsIn struct {
	Numero     string `json:"numero,omitempty" jsonschema:"opcional: só as conversas deste número. Vazio = todos os números"`
	Limit      int    `json:"limit,omitempty" jsonschema:"quantas conversas devolver (padrão 20, máx. 100)"`
	UnreadOnly bool   `json:"unread_only,omitempty" jsonschema:"se true, só conversas com mensagens não lidas"`
	Query      string `json:"query,omitempty" jsonschema:"filtra pelo nome da conversa ou contato"`
}
type listChatsOut struct {
	Chats []ChatSummary `json:"chats"`
}

type readMessagesIn struct {
	Numero     string `json:"numero,omitempty" jsonschema:"opcional: de qual número ler. Vazio = procura a conversa em todos"`
	Chat       string `json:"chat" jsonschema:"a conversa: JID (ex.: 5511999999999@s.whatsapp.net ou ...@g.us), número com DDI ou nome do contato/grupo"`
	Limit      int    `json:"limit,omitempty" jsonschema:"quantas mensagens (padrão 30, máx. 200)"`
	Before     int64  `json:"before,omitempty" jsonschema:"timestamp Unix: devolve só mensagens anteriores (para paginar)"`
	MarkAsRead bool   `json:"mark_as_read,omitempty" jsonschema:"se true, marca a conversa como lida no WhatsApp"`
}
type readMessagesOut struct {
	Numero   string          `json:"numero"`
	Chat     string          `json:"chat"`
	ChatName string          `json:"chat_name,omitempty"`
	Messages []StoredMessage `json:"messages"`
	Note     string          `json:"note,omitempty"`
}

type sendTextIn struct {
	Numero    string `json:"numero,omitempty" jsonschema:"de qual número enviar. Obrigatório quando a pessoa tem mais de um número conectado"`
	To        string `json:"to" jsonschema:"destino: número com DDI (ex.: +55 11 99999-9999), JID ou nome exato do contato/grupo"`
	Text      string `json:"text" jsonschema:"o texto da mensagem"`
	ReplyToID string `json:"reply_to_message_id,omitempty" jsonschema:"opcional: id de uma mensagem para responder citando"`
}
type sendOut struct {
	OK        bool   `json:"ok"`
	From      string `json:"numero"`
	To        string `json:"to"`
	MessageID string `json:"message_id"`
	Timestamp int64  `json:"timestamp"`
}

type sendMediaIn struct {
	Numero   string `json:"numero,omitempty" jsonschema:"de qual número enviar. Obrigatório quando a pessoa tem mais de um número conectado"`
	To       string `json:"to" jsonschema:"destino: número com DDI, JID ou nome exato do contato/grupo"`
	URL      string `json:"url,omitempty" jsonschema:"link público (https) do arquivo; use isto OU base64_data"`
	Base64   string `json:"base64_data,omitempty" jsonschema:"conteúdo do arquivo em base64; use isto OU url"`
	MimeType string `json:"mime_type,omitempty" jsonschema:"tipo do arquivo, ex.: image/jpeg, application/pdf (detectado se vazio)"`
	Caption  string `json:"caption,omitempty" jsonschema:"legenda opcional"`
	Filename string `json:"filename,omitempty" jsonschema:"nome do arquivo (para documentos)"`
}

type searchContactsIn struct {
	Numero string `json:"numero,omitempty" jsonschema:"opcional: procurar só neste número. Vazio = todos"`
	Query  string `json:"query" jsonschema:"parte do nome ou do número"`
	Limit  int    `json:"limit,omitempty" jsonschema:"máximo de resultados (padrão 20)"`
}
type searchContactsOut struct {
	Contacts []Contact `json:"contacts"`
}

type markReadIn struct {
	Numero string `json:"numero,omitempty" jsonschema:"opcional: de qual número. Vazio = procura a conversa em todos"`
	Chat   string `json:"chat" jsonschema:"a conversa: JID, número com DDI ou nome"`
}
type okOut struct {
	OK bool `json:"ok"`
}

const MaxMediaBytes = 16 << 20

// Tools reúne as dependências das ferramentas.
type Tools struct {
	Accounts func() []*Account
	HTTP     *http.Client
	Logf     func(format string, args ...any)
}

// NewMCPServer cria o servidor MCP com todas as ferramentas.
func NewMCPServer(t *Tools, version string) *mcp.Server {
	if t.HTTP == nil {
		t.HTTP = &http.Client{Timeout: 60 * time.Second}
	}
	if t.Logf == nil {
		t.Logf = func(string, ...any) {}
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "muse-wpp", Title: "Muse WPP (WhatsApp)", Version: version}, &mcp.ServerOptions{
		Instructions: "Acesso ao WhatsApp da pessoa, rodando no celular dela. Ela pode ter mais de um número conectado: " +
			"whatsapp_status mostra quais. Use list_chats para ver as conversas, read_messages para ler, send_text/send_media para enviar. " +
			"Quando houver mais de um número, informe \"numero\" ao enviar (pergunte à pessoa se não estiver claro). " +
			"Antes de enviar algo em nome da pessoa, confirme com ela o destinatário e o conteúdo.",
	})
	no := false
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no}
	write := &mcp.ToolAnnotations{DestructiveHint: &no}
	mcp.AddTool(s, &mcp.Tool{Name: "whatsapp_status", Title: "Números conectados", Description: "Mostra quais números de WhatsApp estão conectados neste celular e se cada um está online.", Annotations: ro}, t.status)
	mcp.AddTool(s, &mcp.Tool{Name: "list_chats", Title: "Listar conversas", Description: "Lista as conversas mais recentes do WhatsApp (de todos os números, ou de um), com a última mensagem e quantas não foram lidas.", Annotations: ro}, t.listChats)
	mcp.AddTool(s, &mcp.Tool{Name: "read_messages", Title: "Ler conversa", Description: "Lê as mensagens de uma conversa (contato ou grupo), da mais antiga para a mais recente.", Annotations: ro}, t.readMessages)
	mcp.AddTool(s, &mcp.Tool{Name: "send_text", Title: "Enviar mensagem", Description: "Envia uma mensagem de texto pelo WhatsApp da pessoa.", Annotations: write}, t.sendText)
	mcp.AddTool(s, &mcp.Tool{Name: "send_media", Title: "Enviar arquivo", Description: "Envia imagem, vídeo, áudio ou documento (por link https ou base64) pelo WhatsApp da pessoa.", Annotations: write}, t.sendMedia)
	mcp.AddTool(s, &mcp.Tool{Name: "search_contacts", Title: "Buscar contatos", Description: "Procura contatos e grupos pelo nome ou número.", Annotations: ro}, t.searchContacts)
	mcp.AddTool(s, &mcp.Tool{Name: "mark_as_read", Title: "Marcar como lida", Description: "Marca uma conversa como lida.", Annotations: write}, t.markRead)
	return s
}

func (t *Tools) status(ctx context.Context, _ *mcp.CallToolRequest, _ statusIn) (*mcp.CallToolResult, statusOut, error) {
	out := statusOut{Numeros: []numeroStatus{}, Time: time.Now().Format(time.RFC3339)}
	for _, a := range t.accounts() {
		st := a.WA.Status()
		out.Numeros = append(out.Numeros, numeroStatus{Numero: a.Label(), Nome: st.PushName, Conectado: st.Connected, Estado: st.State})
	}
	if len(out.Numeros) == 0 {
		out.Dica = ErrNoAccount.Error()
	}
	return nil, out, nil
}

func (t *Tools) listChats(ctx context.Context, _ *mcp.CallToolRequest, in listChatsIn) (*mcp.CallToolResult, listChatsOut, error) {
	accs, err := t.scope(in.Numero)
	if err != nil {
		return nil, listChatsOut{}, err
	}
	limit := clamp(in.Limit, 20, 100)
	all := []ChatSummary{}
	for _, a := range accs {
		var chats []ChatSummary
		if q := strings.TrimSpace(in.Query); q != "" {
			chats, err = a.Store.FindChatsByName(ctx, q, limit)
			if in.UnreadOnly {
				chats = filterUnread(chats)
			}
		} else {
			chats, err = a.Store.ListChats(ctx, limit, in.UnreadOnly)
		}
		if err != nil {
			return nil, listChatsOut{}, err
		}
		t.fillNames(ctx, a, chats)
		if len(accs) > 1 {
			for i := range chats {
				chats[i].Numero = a.Label()
			}
		}
		all = append(all, chats...)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].LastTS > all[j].LastTS })
	if len(all) > limit {
		all = all[:limit]
	}
	return nil, listChatsOut{Chats: all}, nil
}

func (t *Tools) readMessages(ctx context.Context, _ *mcp.CallToolRequest, in readMessagesIn) (*mcp.CallToolResult, readMessagesOut, error) {
	a, jid, err := t.findChat(ctx, in.Numero, in.Chat)
	if err != nil {
		return nil, readMessagesOut{}, err
	}
	msgs, err := a.Store.Messages(ctx, jid, clamp(in.Limit, 30, 200), in.Before)
	if err != nil {
		return nil, readMessagesOut{}, err
	}
	out := readMessagesOut{Numero: a.Label(), Chat: jid, ChatName: t.nameFor(ctx, a, jid), Messages: msgs}
	if out.Messages == nil {
		out.Messages = []StoredMessage{}
		out.Note = "Nenhuma mensagem salva desta conversa. O app só guarda o que chegou depois de conectado (e o histórico recente que o WhatsApp enviou na conexão)."
	}
	if in.MarkAsRead && len(msgs) > 0 {
		if err := a.WA.MarkRead(ctx, jid, msgs); err != nil {
			t.Logf("marcar como lida falhou: %v", err)
		}
		_ = a.Store.MarkRead(ctx, jid)
	}
	return nil, out, nil
}

func (t *Tools) sendText(ctx context.Context, _ *mcp.CallToolRequest, in sendTextIn) (*mcp.CallToolResult, sendOut, error) {
	if strings.TrimSpace(in.Text) == "" {
		return nil, sendOut{}, errors.New("o texto está vazio")
	}
	a, err := t.pick(in.Numero, "enviar")
	if err != nil {
		return nil, sendOut{}, err
	}
	if !a.WA.Status().Connected {
		return nil, sendOut{}, ErrNotConnected
	}
	jid, err := t.resolve(ctx, a, in.To, true)
	if err != nil {
		return nil, sendOut{}, err
	}
	id, ts, err := a.WA.SendText(ctx, jid, in.Text, in.ReplyToID)
	if err != nil {
		return nil, sendOut{}, fmt.Errorf("não consegui enviar: %w", err)
	}
	_ = a.Store.SaveMessage(ctx, StoredMessage{Chat: jid, ID: id, FromMe: true, Timestamp: ts, Kind: "text", Text: in.Text}, false)
	t.Logf("Muse enviou texto de %s para %s", maskDigits(a.Phone()), maskJID(jid))
	return nil, sendOut{OK: true, From: a.Label(), To: jid, MessageID: id, Timestamp: ts}, nil
}

func (t *Tools) sendMedia(ctx context.Context, _ *mcp.CallToolRequest, in sendMediaIn) (*mcp.CallToolResult, sendOut, error) {
	a, err := t.pick(in.Numero, "enviar")
	if err != nil {
		return nil, sendOut{}, err
	}
	if !a.WA.Status().Connected {
		return nil, sendOut{}, ErrNotConnected
	}
	if (in.URL == "") == (in.Base64 == "") {
		return nil, sendOut{}, errors.New("informe url OU base64_data (um dos dois)")
	}
	jid, err := t.resolve(ctx, a, in.To, true)
	if err != nil {
		return nil, sendOut{}, err
	}
	var data []byte
	mimeType := in.MimeType
	if in.URL != "" {
		data, mimeType, err = t.download(ctx, in.URL, mimeType)
		if err != nil {
			return nil, sendOut{}, err
		}
	} else {
		data, err = base64.StdEncoding.DecodeString(stripDataURL(in.Base64))
		if err != nil {
			return nil, sendOut{}, errors.New("base64_data inválido")
		}
		if len(data) > MaxMediaBytes {
			return nil, sendOut{}, errors.New("arquivo maior que 16 MB")
		}
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	id, ts, err := a.WA.SendMedia(ctx, jid, data, mimeType, in.Caption, in.Filename)
	if err != nil {
		return nil, sendOut{}, fmt.Errorf("não consegui enviar: %w", err)
	}
	kind := mediaKind(mimeType)
	_ = a.Store.SaveMessage(ctx, StoredMessage{Chat: jid, ID: id, FromMe: true, Timestamp: ts, Kind: kind, Text: describeMedia(kind, in.Caption, in.Filename)}, false)
	t.Logf("Muse enviou %s de %s para %s", kind, maskDigits(a.Phone()), maskJID(jid))
	return nil, sendOut{OK: true, From: a.Label(), To: jid, MessageID: id, Timestamp: ts}, nil
}

func (t *Tools) searchContacts(ctx context.Context, _ *mcp.CallToolRequest, in searchContactsIn) (*mcp.CallToolResult, searchContactsOut, error) {
	q := strings.ToLower(strings.TrimSpace(in.Query))
	if q == "" {
		return nil, searchContactsOut{}, errors.New("informe o que procurar")
	}
	accs, err := t.scope(in.Numero)
	if err != nil {
		return nil, searchContactsOut{}, err
	}
	limit := clamp(in.Limit, 20, 100)
	qd := digits(q)
	out := []Contact{}
	for _, a := range accs {
		tag := ""
		if len(accs) > 1 {
			tag = a.Label()
		}
		all, err := a.WA.Contacts(ctx)
		if err != nil {
			return nil, searchContactsOut{}, err
		}
		seen := map[string]bool{}
		n := 0
		for _, c := range all {
			if strings.Contains(strings.ToLower(c.Name), q) || (qd != "" && len(qd) >= 4 && strings.Contains(c.Phone, qd)) {
				c.Numero = tag
				out = append(out, c)
				seen[c.JID] = true
				if n++; n >= limit {
					break
				}
			}
		}
		if n < limit {
			groups, _ := a.Store.FindChatsByName(ctx, in.Query, limit-n)
			for _, g := range groups {
				if !seen[g.JID] {
					out = append(out, Contact{JID: g.JID, Name: g.Name, Numero: tag})
				}
			}
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return nil, searchContactsOut{Contacts: out}, nil
}

func (t *Tools) markRead(ctx context.Context, _ *mcp.CallToolRequest, in markReadIn) (*mcp.CallToolResult, okOut, error) {
	a, jid, err := t.findChat(ctx, in.Numero, in.Chat)
	if err != nil {
		return nil, okOut{}, err
	}
	msgs, _ := a.Store.Messages(ctx, jid, 50, 0)
	if err := a.WA.MarkRead(ctx, jid, msgs); err != nil {
		t.Logf("marcar como lida falhou: %v", err)
	}
	return nil, okOut{OK: true}, a.Store.MarkRead(ctx, jid)
}

// ---------- resolução de destinatário ----------

var jidRe = regexp.MustCompile(`^[0-9a-zA-Z.\-_:]+@(s\.whatsapp\.net|g\.us|lid|broadcast|newsletter)$`)

// resolve transforma "número", "JID" ou "nome" em um JID, dentro de uma conta.
// forSend=true confere no WhatsApp se o número existe.
func (t *Tools) resolve(ctx context.Context, a *Account, who string, forSend bool) (string, error) {
	who = strings.TrimSpace(who)
	if who == "" {
		return "", errors.New("informe a conversa ou o destinatário")
	}
	if jidRe.MatchString(who) {
		return who, nil
	}
	d := digits(who)
	looksLikePhone := len(d) >= 8 && len(d) <= 15 && len(d)*2 >= len(strings.ReplaceAll(who, " ", ""))
	if looksLikePhone {
		if forSend || a.WA.Status().Connected {
			jid, ok, err := a.WA.LookupPhone(ctx, d)
			if err == nil {
				if !ok {
					return "", fmt.Errorf("o número +%s não tem WhatsApp (confira o DDI e o DDD)", d)
				}
				return jid, nil
			}
			if forSend {
				return "", fmt.Errorf("não consegui conferir o número: %w", err)
			}
		}
		return d + "@s.whatsapp.net", nil
	}
	// por nome: conversas salvas + contatos
	cands := map[string]string{}
	chats, _ := a.Store.FindChatsByName(ctx, who, 10)
	for _, c := range chats {
		cands[c.JID] = c.Name
	}
	if contacts, err := a.WA.Contacts(ctx); err == nil {
		lw := strings.ToLower(who)
		for _, c := range contacts {
			if strings.Contains(strings.ToLower(c.Name), lw) {
				cands[c.JID] = c.Name
			}
		}
	}
	// nome exato ganha
	var exact []string
	for j, n := range cands {
		if strings.EqualFold(n, who) {
			exact = append(exact, j)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(cands) == 1 {
		for j := range cands {
			return j, nil
		}
	}
	if len(cands) == 0 {
		return "", fmt.Errorf("não encontrei \"%s\"; use search_contacts ou informe o número com DDI", who)
	}
	var list []string
	for j, n := range cands {
		list = append(list, fmt.Sprintf("%s (%s)", n, j))
		if len(list) == 8 {
			break
		}
	}
	return "", fmt.Errorf("mais de uma conversa combina com \"%s\": %s. Informe o JID exato", who, strings.Join(list, "; "))
}

func (t *Tools) fillNames(ctx context.Context, a *Account, chats []ChatSummary) {
	var contacts map[string]string
	for i := range chats {
		if chats[i].Name != "" {
			continue
		}
		if contacts == nil {
			contacts = map[string]string{}
			if all, err := a.WA.Contacts(ctx); err == nil {
				for _, c := range all {
					contacts[c.JID] = c.Name
				}
			}
		}
		if n := contacts[chats[i].JID]; n != "" {
			chats[i].Name = n
		} else {
			chats[i].Name = phoneFromJID(chats[i].JID)
		}
	}
}

func (t *Tools) nameFor(ctx context.Context, a *Account, jid string) string {
	if n := a.Store.ChatName(ctx, jid); n != "" {
		return n
	}
	if all, err := a.WA.Contacts(ctx); err == nil {
		for _, c := range all {
			if c.JID == jid {
				return c.Name
			}
		}
	}
	return phoneFromJID(jid)
}

func (t *Tools) download(ctx context.Context, url, mimeType string) ([]byte, string, error) {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return nil, "", errors.New("url precisa começar com https://")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("não consegui baixar o arquivo: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("o link respondeu %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxMediaBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > MaxMediaBytes {
		return nil, "", errors.New("arquivo maior que 16 MB")
	}
	if mimeType == "" {
		mimeType = strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
		if mimeType == "" || mimeType == "application/octet-stream" {
			mimeType = http.DetectContentType(data)
		}
	}
	return data, mimeType, nil
}

// ---------- utilidades ----------

func clamp(v, def, max int) int {
	if v <= 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}

func filterUnread(in []ChatSummary) []ChatSummary {
	var out []ChatSummary
	for _, c := range in {
		if c.Unread > 0 {
			out = append(out, c)
		}
	}
	return out
}

func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func phoneFromJID(jid string) string {
	user, server, _ := strings.Cut(jid, "@")
	if server == "s.whatsapp.net" {
		return "+" + user
	}
	return jid
}

func maskJID(jid string) string {
	user, server, _ := strings.Cut(jid, "@")
	if len(user) > 4 {
		user = strings.Repeat("•", len(user)-4) + user[len(user)-4:]
	}
	return user + "@" + server
}

func stripDataURL(s string) string {
	if strings.HasPrefix(s, "data:") {
		if _, after, ok := strings.Cut(s, ","); ok {
			return after
		}
	}
	return strings.TrimSpace(s)
}

func mediaKind(mimeType string) string {
	switch {
	case strings.HasPrefix(mimeType, "image/") && mimeType != "image/webp":
		return "image"
	case strings.HasPrefix(mimeType, "video/"):
		return "video"
	case strings.HasPrefix(mimeType, "audio/"):
		return "audio"
	default:
		return "document"
	}
}

func describeMedia(kind, caption, filename string) string {
	label := map[string]string{"image": "[imagem]", "video": "[vídeo]", "audio": "[áudio]", "document": "[documento]"}[kind]
	if filename != "" && kind == "document" {
		label = "[documento: " + filename + "]"
	}
	if caption != "" {
		return label + " " + caption
	}
	return label
}
