package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// WA é a implementação real do Messenger usando o whatsmeow.
type WA struct {
	store     *MsgStore
	container *sqlstore.Container
	logf      func(string, ...any)
	onChange  func()

	mu        sync.Mutex
	cli       *whatsmeow.Client
	state     string
	pairing   bool
	contacts  []Contact
	contactTS time.Time
}

func init() {
	store.SetOSInfo("Muse WPP", [3]uint32{1, 0, 0})
	store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_CHROME.Enum()
}

func NewWA(ctx context.Context, dataDir string, ms *MsgStore, logf func(string, ...any), onChange func()) (*WA, error) {
	dsn := "file:" + filepath.Join(dataDir, "wa.db") + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	c, err := sqlstore.New(ctx, "sqlite", dsn, waLog.Noop)
	if err != nil {
		return nil, fmt.Errorf("abrir sessão do WhatsApp: %w", err)
	}
	w := &WA{store: ms, container: c, logf: logf, onChange: onChange, state: "not_paired"}
	if err := w.newClient(ctx); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *WA) newClient(ctx context.Context) error {
	dev, err := w.container.GetFirstDevice(ctx)
	if err != nil {
		return err
	}
	cli := whatsmeow.NewClient(dev, waLog.Noop)
	cli.EnableAutoReconnect = true
	cli.AutomaticMessageRerequestFromPhone = true
	cli.AddEventHandler(w.handle)
	w.mu.Lock()
	w.cli = cli
	if dev.ID == nil {
		w.state = "not_paired"
	} else {
		w.state = "disconnected"
	}
	w.mu.Unlock()
	return nil
}

func (w *WA) client() *whatsmeow.Client {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cli
}

// Start conecta se já houver sessão pareada.
func (w *WA) Start() error {
	cli := w.client()
	if cli.Store.ID == nil {
		w.setState("not_paired")
		return nil
	}
	w.setState("connecting")
	return cli.Connect()
}

func (w *WA) Stop() {
	if cli := w.client(); cli != nil {
		cli.Disconnect()
	}
	w.container.Close()
}

// Pair abre a conexão e pede o código de pareamento para o número (só dígitos, com DDI).
func (w *WA) Pair(ctx context.Context, phone string) (string, error) {
	phone = digits(phone)
	if len(phone) < 10 || len(phone) > 15 {
		return "", errors.New("número inválido: use DDI + DDD + número, ex.: 5511999999999")
	}
	cli := w.client()
	if cli.Store.ID != nil {
		return "", errors.New("o WhatsApp já está conectado; desconecte antes de parear outro número")
	}
	w.mu.Lock()
	if w.pairing {
		w.mu.Unlock()
		cli.Disconnect()
		w.mu.Lock()
	}
	w.pairing = true
	w.mu.Unlock()

	qr, err := cli.GetQRChannel(context.Background())
	if err != nil {
		w.endPairing()
		return "", err
	}
	if err := cli.Connect(); err != nil {
		w.endPairing()
		return "", fmt.Errorf("sem conexão com o WhatsApp: %w", err)
	}
	w.setState("pairing")
	select {
	case first, ok := <-qr:
		if !ok || first.Event != "code" {
			w.endPairing()
			return "", fmt.Errorf("o WhatsApp não aceitou a conexão (%s)", first.Event)
		}
	case <-time.After(30 * time.Second):
		cli.Disconnect()
		w.endPairing()
		return "", errors.New("o WhatsApp demorou para responder; tente de novo")
	case <-ctx.Done():
		cli.Disconnect()
		w.endPairing()
		return "", ctx.Err()
	}
	code, err := cli.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
	if err != nil {
		cli.Disconnect()
		w.endPairing()
		return "", fmt.Errorf("não consegui gerar o código: %w", err)
	}
	go func() {
		for item := range qr {
			switch item.Event {
			case "success":
				w.logf("WhatsApp pareado com sucesso")
			case "code":
			default:
				w.logf("pareamento terminou: %s", item.Event)
			}
		}
		w.endPairing()
		if w.client().Store.ID == nil {
			w.setState("not_paired")
		}
	}()
	w.logf("código de pareamento gerado para +%s", maskDigits(phone))
	return code, nil
}

func (w *WA) endPairing() {
	w.mu.Lock()
	w.pairing = false
	w.mu.Unlock()
}

// Logout desconecta o aparelho do WhatsApp e apaga o histórico local.
func (w *WA) Logout(ctx context.Context) error {
	cli := w.client()
	if cli.Store.ID != nil {
		if err := cli.Logout(ctx); err != nil {
			w.logf("logout no servidor falhou (%v); apagando a sessão local mesmo assim", err)
			cli.Disconnect()
			_ = cli.Store.Delete(ctx)
		}
	} else {
		cli.Disconnect()
	}
	_ = w.store.Clear(ctx)
	if err := w.newClient(ctx); err != nil {
		return err
	}
	w.setState("not_paired")
	return nil
}

func (w *WA) setState(s string) {
	w.mu.Lock()
	changed := w.state != s
	w.state = s
	w.mu.Unlock()
	if changed && w.onChange != nil {
		w.onChange()
	}
}

func (w *WA) Status() WAStatus {
	cli := w.client()
	w.mu.Lock()
	st := WAStatus{State: w.state}
	w.mu.Unlock()
	st.LoggedIn = cli.IsLoggedIn()
	st.Connected = cli.IsConnected() && st.LoggedIn
	if cli.Store.ID != nil {
		st.Phone = "+" + cli.Store.ID.User
		st.PushName = cli.Store.PushName
	}
	if st.Connected {
		st.State = "connected"
	}
	return st
}

// ---------- eventos ----------

func (w *WA) handle(evt any) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	switch e := evt.(type) {
	case *events.Connected:
		w.setState("connected")
		w.logf("WhatsApp conectado")
		if cli := w.client(); cli.Store.PushName != "" {
			_ = cli.SendPresence(ctx, types.PresenceUnavailable)
		}
	case *events.Disconnected:
		w.setState("connecting")
		w.logf("WhatsApp desconectado; reconectando…")
	case *events.PairSuccess:
		w.logf("pareado como +%s", maskDigits(e.ID.User))
		w.setState("connecting")
	case *events.LoggedOut:
		w.logf("o WhatsApp encerrou esta conexão (motivo %v); é preciso conectar de novo", e.Reason)
		_ = w.store.Clear(ctx)
		go func() {
			if err := w.newClient(context.Background()); err != nil {
				w.logf("erro ao reiniciar o cliente: %v", err)
			}
			w.setState("logged_out")
		}()
	case *events.StreamReplaced:
		w.logf("esta sessão foi aberta em outro lugar")
		w.setState("disconnected")
	case *events.Message:
		w.saveEvent(ctx, e, true)
	case *events.HistorySync:
		w.saveHistory(ctx, e)
	case *events.PushName:
		w.invalidateContacts()
	case *events.Contact:
		w.invalidateContacts()
	case *events.GroupInfo:
		if e.Name != nil {
			_ = w.store.SetChatName(ctx, e.JID.String(), e.Name.Name)
		}
	case *events.JoinedGroup:
		_ = w.store.SetChatName(ctx, e.JID.String(), e.GroupName.Name)
	}
}

func (w *WA) saveEvent(ctx context.Context, e *events.Message, live bool) {
	kind, text := extractText(e.Message)
	if kind == "" {
		return
	}
	chat := w.canonical(ctx, e.Info.Chat)
	sender := w.canonical(ctx, e.Info.Sender)
	m := StoredMessage{
		Chat:       chat.String(),
		ID:         e.Info.ID,
		Sender:     sender.ToNonAD().String(),
		SenderName: e.Info.PushName,
		FromMe:     e.Info.IsFromMe,
		Timestamp:  e.Info.Timestamp.Unix(),
		Kind:       kind,
		Text:       text,
	}
	if err := w.store.SaveMessage(ctx, m, live); err != nil {
		w.logf("erro ao salvar mensagem: %v", err)
	}
	if live && e.Info.IsGroup && w.store.ChatName(ctx, m.Chat) == "" {
		go w.fetchGroupName(e.Info.Chat)
	}
}

func (w *WA) fetchGroupName(jid types.JID) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if info, err := w.client().GetGroupInfo(ctx, jid); err == nil {
		_ = w.store.SetChatName(ctx, jid.String(), info.Name)
	}
}

func (w *WA) saveHistory(ctx context.Context, e *events.HistorySync) {
	cli := w.client()
	n := 0
	for _, conv := range e.Data.GetConversations() {
		jid, err := types.ParseJID(conv.GetID())
		if err != nil || jid.Server == types.BroadcastServer {
			continue
		}
		for _, hm := range conv.GetMessages() {
			evt, err := cli.ParseWebMessage(jid, hm.GetMessage())
			if err != nil {
				continue
			}
			w.saveEvent(ctx, evt, false)
			n++
		}
		name := conv.GetName()
		if name == "" {
			name = conv.GetDisplayName()
		}
		chat := w.canonical(ctx, jid)
		_ = w.store.UpsertChat(ctx, chat.String(), name, int64(conv.GetConversationTimestamp()), int(conv.GetUnreadCount()))
	}
	if n > 0 {
		w.logf("histórico recebido: %d mensagens", n)
	}
}

// canonical troca o identificador oculto (LID) pelo número quando o WhatsApp já informou o vínculo.
func (w *WA) canonical(ctx context.Context, jid types.JID) types.JID {
	if jid.Server != types.HiddenUserServer {
		return jid
	}
	if pn, err := w.client().Store.LIDs.GetPNForLID(ctx, jid.ToNonAD()); err == nil && !pn.IsEmpty() {
		return pn
	}
	return jid
}

// ---------- Messenger ----------

func (w *WA) LookupPhone(ctx context.Context, phone string) (string, bool, error) {
	cli := w.client()
	if !cli.IsLoggedIn() {
		return "", false, ErrNotConnected
	}
	res, err := cli.IsOnWhatsApp(ctx, []string{"+" + phone})
	if err != nil {
		return "", false, err
	}
	if len(res) == 0 || !res[0].IsIn {
		return "", false, nil
	}
	return res[0].JID.ToNonAD().String(), true, nil
}

func (w *WA) SendText(ctx context.Context, jidStr, text, replyTo string) (string, int64, error) {
	cli := w.client()
	jid, err := types.ParseJID(jidStr)
	if err != nil {
		return "", 0, err
	}
	msg := &waE2E.Message{Conversation: proto.String(text)}
	if replyTo != "" {
		if q, ok := w.store.Get(ctx, jidStr, replyTo); ok {
			ci := &waE2E.ContextInfo{StanzaID: proto.String(q.ID), QuotedMessage: &waE2E.Message{Conversation: proto.String(q.Text)}}
			if q.FromMe {
				ci.Participant = proto.String(cli.Store.ID.ToNonAD().String())
			} else if q.Sender != "" {
				ci.Participant = proto.String(q.Sender)
			}
			msg = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(text), ContextInfo: ci}}
		}
	}
	resp, err := cli.SendMessage(ctx, jid, msg)
	if err != nil {
		return "", 0, err
	}
	return resp.ID, resp.Timestamp.Unix(), nil
}

func (w *WA) SendMedia(ctx context.Context, jidStr string, data []byte, mimeType, caption, filename string) (string, int64, error) {
	cli := w.client()
	jid, err := types.ParseJID(jidStr)
	if err != nil {
		return "", 0, err
	}
	kind := mediaKind(mimeType)
	mt := map[string]whatsmeow.MediaType{"image": whatsmeow.MediaImage, "video": whatsmeow.MediaVideo, "audio": whatsmeow.MediaAudio, "document": whatsmeow.MediaDocument}[kind]
	up, err := cli.Upload(ctx, data, mt)
	if err != nil {
		return "", 0, fmt.Errorf("upload: %w", err)
	}
	size := proto.Uint64(uint64(len(data)))
	var msg *waE2E.Message
	switch kind {
	case "image":
		msg = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size, Mimetype: &mimeType, Caption: strPtr(caption)}}
	case "video":
		msg = &waE2E.Message{VideoMessage: &waE2E.VideoMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size, Mimetype: &mimeType, Caption: strPtr(caption)}}
	case "audio":
		ptt := strings.Contains(mimeType, "ogg")
		msg = &waE2E.Message{AudioMessage: &waE2E.AudioMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size, Mimetype: &mimeType, PTT: &ptt}}
	default:
		if filename == "" {
			filename = "arquivo"
		}
		msg = &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size, Mimetype: &mimeType,
			FileName: &filename, Title: &filename, Caption: strPtr(caption)}}
	}
	resp, err := cli.SendMessage(ctx, jid, msg)
	if err != nil {
		return "", 0, err
	}
	if kind == "audio" && caption != "" {
		_, _, _ = w.SendText(ctx, jidStr, caption, "")
	}
	return resp.ID, resp.Timestamp.Unix(), nil
}

func (w *WA) invalidateContacts() {
	w.mu.Lock()
	w.contacts = nil
	w.mu.Unlock()
}

func (w *WA) Contacts(ctx context.Context) ([]Contact, error) {
	w.mu.Lock()
	if w.contacts != nil && time.Since(w.contactTS) < time.Minute {
		c := w.contacts
		w.mu.Unlock()
		return c, nil
	}
	w.mu.Unlock()
	cli := w.client()
	if cli.Store.ID == nil {
		return nil, nil
	}
	all, err := cli.Store.Contacts.GetAllContacts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Contact, 0, len(all))
	for jid, info := range all {
		name := firstNonEmpty(info.FullName, info.FirstName, info.BusinessName, info.PushName)
		if name == "" {
			continue
		}
		c := w.canonical(ctx, jid)
		if c.Server == types.HiddenUserServer {
			continue // sem número conhecido; aparece de novo quando o vínculo chegar
		}
		ct := Contact{JID: c.String(), Name: name}
		if c.Server == types.DefaultUserServer {
			ct.Phone = c.User
		}
		out = append(out, ct)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	w.mu.Lock()
	w.contacts, w.contactTS = out, time.Now()
	w.mu.Unlock()
	return out, nil
}

func (w *WA) MarkRead(ctx context.Context, chatStr string, msgs []StoredMessage) error {
	cli := w.client()
	chat, err := types.ParseJID(chatStr)
	if err != nil {
		return err
	}
	bySender := map[string][]types.MessageID{}
	for _, m := range msgs {
		if !m.FromMe {
			bySender[m.Sender] = append(bySender[m.Sender], m.ID)
		}
	}
	for s, ids := range bySender {
		sender := types.EmptyJID
		if chat.Server == types.GroupServer {
			sender, _ = types.ParseJID(s)
		}
		if err := cli.MarkRead(ctx, ids, time.Now(), chat, sender); err != nil {
			return err
		}
	}
	return nil
}

// extractText resume qualquer mensagem em (tipo, texto legível). Tipo vazio = ignorar.
func extractText(m *waE2E.Message) (string, string) {
	if m == nil {
		return "", ""
	}
	switch {
	case m.GetConversation() != "":
		return "text", m.GetConversation()
	case m.GetExtendedTextMessage() != nil:
		return "text", m.GetExtendedTextMessage().GetText()
	case m.GetImageMessage() != nil:
		return "image", describeMedia("image", m.GetImageMessage().GetCaption(), "")
	case m.GetVideoMessage() != nil:
		return "video", describeMedia("video", m.GetVideoMessage().GetCaption(), "")
	case m.GetAudioMessage() != nil:
		if m.GetAudioMessage().GetPTT() {
			return "audio", "[mensagem de voz]"
		}
		return "audio", "[áudio]"
	case m.GetDocumentMessage() != nil:
		d := m.GetDocumentMessage()
		return "document", describeMedia("document", d.GetCaption(), d.GetFileName())
	case m.GetStickerMessage() != nil:
		return "sticker", "[figurinha]"
	case m.GetLocationMessage() != nil:
		l := m.GetLocationMessage()
		return "location", fmt.Sprintf("[localização %.5f,%.5f] %s", l.GetDegreesLatitude(), l.GetDegreesLongitude(), l.GetName())
	case m.GetContactMessage() != nil:
		return "contact", "[contato] " + m.GetContactMessage().GetDisplayName()
	case m.GetPollCreationMessage() != nil:
		return "poll", "[enquete] " + m.GetPollCreationMessage().GetName()
	case m.GetPollCreationMessageV3() != nil:
		return "poll", "[enquete] " + m.GetPollCreationMessageV3().GetName()
	}
	return "", ""
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func maskDigits(d string) string {
	if len(d) <= 4 {
		return d
	}
	return strings.Repeat("•", len(d)-4) + d[len(d)-4:]
}
