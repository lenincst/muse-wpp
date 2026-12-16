package core

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// MsgStore guarda um histórico local das conversas. O WhatsApp (whatsmeow) não
// mantém histórico, então tudo o que chega (ao vivo ou pela sincronização
// inicial) é salvo aqui para as ferramentas de leitura.
type MsgStore struct {
	db *sql.DB
}

type StoredMessage struct {
	Chat       string `json:"chat"`
	ID         string `json:"id"`
	Sender     string `json:"sender"`
	SenderName string `json:"sender_name,omitempty"`
	FromMe     bool   `json:"from_me"`
	Timestamp  int64  `json:"timestamp"`
	Kind       string `json:"kind"`
	Text       string `json:"text"`
}

type ChatSummary struct {
	JID         string `json:"jid"`
	Name        string `json:"name"`
	IsGroup     bool   `json:"is_group"`
	LastTS      int64  `json:"last_timestamp"`
	Unread      int    `json:"unread"`
	LastMessage string `json:"last_message,omitempty"`
	Numero      string `json:"numero,omitempty"` // de qual número do WhatsApp (quando há mais de um)
}

const schema = `
CREATE TABLE IF NOT EXISTS chats (
	jid TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	last_ts INTEGER NOT NULL DEFAULT 0,
	unread INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS messages (
	chat TEXT NOT NULL,
	id TEXT NOT NULL,
	sender TEXT NOT NULL DEFAULT '',
	sender_name TEXT NOT NULL DEFAULT '',
	from_me INTEGER NOT NULL DEFAULT 0,
	ts INTEGER NOT NULL,
	kind TEXT NOT NULL DEFAULT 'text',
	text TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (chat, id)
);
CREATE INDEX IF NOT EXISTS messages_chat_ts ON messages(chat, ts);
`

func OpenMsgStore(path string) (*MsgStore, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("criar tabelas: %w", err)
	}
	return &MsgStore{db: db}, nil
}

func (s *MsgStore) Close() error { return s.db.Close() }

// SaveMessage grava a mensagem (ignora duplicadas) e atualiza o resumo da conversa.
// countUnread indica se a mensagem deve contar como não lida (mensagem nova recebida).
func (s *MsgStore) SaveMessage(ctx context.Context, m StoredMessage, countUnread bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO messages(chat,id,sender,sender_name,from_me,ts,kind,text) VALUES(?,?,?,?,?,?,?,?)`,
		m.Chat, m.ID, m.Sender, m.SenderName, boolInt(m.FromMe), m.Timestamp, m.Kind, m.Text)
	if err != nil {
		return err
	}
	inserted, _ := res.RowsAffected()
	unread := 0
	if inserted > 0 && countUnread && !m.FromMe {
		unread = 1
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO chats(jid,last_ts,unread) VALUES(?,?,?)
		ON CONFLICT(jid) DO UPDATE SET last_ts=MAX(last_ts,excluded.last_ts), unread=CASE WHEN ? THEN 0 ELSE unread+excluded.unread END`,
		m.Chat, m.Timestamp, unread, m.FromMe && inserted > 0); err != nil {
		return err
	}
	return tx.Commit()
}

// UpsertChat registra nome/não lidas vindos da sincronização de histórico.
func (s *MsgStore) UpsertChat(ctx context.Context, jid, name string, lastTS int64, unread int) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO chats(jid,name,last_ts,unread) VALUES(?,?,?,?)
		ON CONFLICT(jid) DO UPDATE SET name=CASE WHEN excluded.name<>'' THEN excluded.name ELSE name END,
		last_ts=MAX(last_ts,excluded.last_ts), unread=MAX(unread,excluded.unread)`, jid, name, lastTS, unread)
	return err
}

func (s *MsgStore) SetChatName(ctx context.Context, jid, name string) error {
	if name == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO chats(jid,name) VALUES(?,?) ON CONFLICT(jid) DO UPDATE SET name=excluded.name`, jid, name)
	return err
}

func (s *MsgStore) MarkRead(ctx context.Context, jid string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE chats SET unread=0 WHERE jid=?`, jid)
	return err
}

func (s *MsgStore) ListChats(ctx context.Context, limit int, unreadOnly bool) ([]ChatSummary, error) {
	q := `SELECT c.jid, c.name, c.last_ts, c.unread,
		COALESCE((SELECT CASE WHEN m.from_me THEN 'Você: ' ELSE '' END || m.text FROM messages m WHERE m.chat=c.jid ORDER BY m.ts DESC LIMIT 1),'')
		FROM chats c WHERE c.last_ts>0`
	if unreadOnly {
		q += ` AND c.unread>0`
	}
	q += ` ORDER BY c.last_ts DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatSummary
	for rows.Next() {
		var c ChatSummary
		if err := rows.Scan(&c.JID, &c.Name, &c.LastTS, &c.Unread, &c.LastMessage); err != nil {
			return nil, err
		}
		c.IsGroup = strings.HasSuffix(c.JID, "@g.us")
		c.LastMessage = truncate(c.LastMessage, 120)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ChatName devolve o nome salvo da conversa (pode ser vazio).
func (s *MsgStore) ChatName(ctx context.Context, jid string) string {
	var n string
	_ = s.db.QueryRowContext(ctx, `SELECT name FROM chats WHERE jid=?`, jid).Scan(&n)
	return n
}

// FindChatsByName procura conversas pelo nome salvo.
func (s *MsgStore) FindChatsByName(ctx context.Context, query string, limit int) ([]ChatSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT jid,name,last_ts,unread FROM chats WHERE name LIKE ? ESCAPE '\' ORDER BY last_ts DESC LIMIT ?`,
		"%"+escapeLike(query)+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatSummary
	for rows.Next() {
		var c ChatSummary
		if err := rows.Scan(&c.JID, &c.Name, &c.LastTS, &c.Unread); err != nil {
			return nil, err
		}
		c.IsGroup = strings.HasSuffix(c.JID, "@g.us")
		out = append(out, c)
	}
	return out, rows.Err()
}

// Messages devolve as últimas `limit` mensagens da conversa (antes de `before`, se > 0),
// em ordem cronológica.
func (s *MsgStore) Messages(ctx context.Context, chat string, limit int, before int64) ([]StoredMessage, error) {
	if before <= 0 {
		before = 1<<62 - 1
	}
	rows, err := s.db.QueryContext(ctx, `SELECT chat,id,sender,sender_name,from_me,ts,kind,text FROM messages
		WHERE chat=? AND ts<? ORDER BY ts DESC LIMIT ?`, chat, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredMessage
	for rows.Next() {
		var m StoredMessage
		var fromMe int
		if err := rows.Scan(&m.Chat, &m.ID, &m.Sender, &m.SenderName, &fromMe, &m.Timestamp, &m.Kind, &m.Text); err != nil {
			return nil, err
		}
		m.FromMe = fromMe == 1
		out = append(out, m)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// Get busca uma mensagem pelo id.
func (s *MsgStore) Get(ctx context.Context, chat, id string) (StoredMessage, bool) {
	var m StoredMessage
	var fromMe int
	err := s.db.QueryRowContext(ctx, `SELECT chat,id,sender,sender_name,from_me,ts,kind,text FROM messages WHERE chat=? AND id=?`, chat, id).
		Scan(&m.Chat, &m.ID, &m.Sender, &m.SenderName, &fromMe, &m.Timestamp, &m.Kind, &m.Text)
	m.FromMe = fromMe == 1
	return m, err == nil
}

// Prune apaga mensagens mais antigas que maxAge, para o arquivo não crescer sem limite.
func (s *MsgStore) Prune(ctx context.Context, maxAge time.Duration) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM messages WHERE ts<?`, time.Now().Add(-maxAge).Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Clear apaga todo o histórico (usado ao desconectar o WhatsApp).
func (s *MsgStore) Clear(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM messages; DELETE FROM chats;`)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
