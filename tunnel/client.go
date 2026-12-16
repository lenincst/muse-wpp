package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Client mantém a ligação de saída do celular com o relay, reconectando sozinho.
type Client struct {
	URL      string // ex.: wss://lecodaro.com/muse-wpp/tunnel
	DeviceID string
	Secret   string
	Version  string
	Handler  http.Handler // atende as requisições repassadas (o servidor MCP)
	Logf     func(string, ...any)
	OnState  func(online bool, detail string)

	mu      sync.Mutex
	keyHash string
	kick    chan struct{}
	online  bool
	conn    *websocket.Conn
}

func (c *Client) SetKeyHash(h string) {
	c.mu.Lock()
	c.keyHash = h
	conn := c.conn
	c.mu.Unlock()
	// reconecta para o relay aprender a chave nova
	if conn != nil {
		conn.Close(websocket.StatusNormalClosure, "nova chave")
	}
}

// Reconnect derruba a conexão atual e tenta de novo na hora (ex.: a rede mudou).
func (c *Client) Reconnect() {
	c.mu.Lock()
	conn := c.conn
	k := c.kick
	c.mu.Unlock()
	if conn != nil {
		conn.Close(websocket.StatusGoingAway, "rede mudou")
	}
	if k != nil {
		select {
		case k <- struct{}{}:
		default:
		}
	}
}

func (c *Client) Online() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.online
}

func (c *Client) setOnline(v bool, detail string) {
	c.mu.Lock()
	changed := c.online != v
	c.online = v
	c.mu.Unlock()
	if changed && c.OnState != nil {
		c.OnState(v, detail)
	}
}

// Run fica conectando até ctx ser cancelado.
func (c *Client) Run(ctx context.Context) {
	if c.Logf == nil {
		c.Logf = func(string, ...any) {}
	}
	c.mu.Lock()
	c.kick = make(chan struct{}, 1)
	c.mu.Unlock()
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := c.session(ctx)
		c.setOnline(false, errString(err))
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		wait := backoff + time.Duration(rand.Int64N(int64(backoff/2)+1))
		var fe *frameError
		if errors.As(err, &fe) && fe.code == ErrCodeBadSecret {
			wait = 5 * time.Minute
		}
		c.Logf("ligação com o relay caiu (%v); nova tentativa em %s", err, wait.Round(time.Second))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		case <-c.kick:
		}
		backoff = min(backoff*2, time.Minute)
	}
}

type frameError struct{ code, msg string }

func (e *frameError) Error() string { return e.code + ": " + e.msg }

func (c *Client) session(ctx context.Context) error {
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	conn, _, err := websocket.Dial(dctx, c.URL, &websocket.DialOptions{
		HTTPHeader: http.Header{"User-Agent": {"MuseWPP/" + c.Version}},
	})
	cancel()
	if err != nil {
		return fmt.Errorf("conectar: %w", err)
	}
	conn.SetReadLimit(MaxFrameBytes)
	c.mu.Lock()
	c.conn = conn
	kh := c.keyHash
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.conn = nil
		c.mu.Unlock()
		conn.CloseNow()
	}()

	sctx, scancel := context.WithCancel(ctx)
	defer scancel()
	var wmu sync.Mutex
	write := func(f Frame) error {
		b, err := json.Marshal(f)
		if err != nil {
			return err
		}
		wmu.Lock()
		defer wmu.Unlock()
		wctx, cancel := context.WithTimeout(sctx, 60*time.Second)
		defer cancel()
		return conn.Write(wctx, websocket.MessageText, b)
	}

	if err := write(Frame{T: TypeHello, Device: c.DeviceID, Secret: c.Secret, KeyHash: kh, Version: c.Version}); err != nil {
		return err
	}
	hctx, hcancel := context.WithTimeout(sctx, 15*time.Second)
	f, err := readFrame(hctx, conn)
	hcancel()
	if err != nil {
		return fmt.Errorf("aguardando relay: %w", err)
	}
	if f.T == TypeErr {
		return &frameError{f.Code, f.Msg}
	}
	if f.T != TypeOK {
		return fmt.Errorf("resposta inesperada do relay: %s", f.T)
	}
	c.setOnline(true, "")
	c.Logf("ligação com o relay ativa")

	// keepalive: atravessa NAT de operadora e detecta conexão morta
	go func() {
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-t.C:
				pctx, cancel := context.WithTimeout(sctx, 20*time.Second)
				err := conn.Ping(pctx)
				cancel()
				if err != nil {
					conn.Close(websocket.StatusGoingAway, "ping sem resposta")
					return
				}
			}
		}
	}()

	sem := make(chan struct{}, 8)
	for {
		f, err := readFrame(sctx, conn)
		if err != nil {
			return err
		}
		if f.T != TypeReq {
			continue
		}
		sem <- struct{}{}
		go func(f Frame) {
			defer func() { <-sem }()
			res := c.serve(sctx, f)
			if err := write(res); err != nil {
				c.Logf("falha ao responder ao relay: %v", err)
			}
		}(f)
	}
}

func (c *Client) serve(ctx context.Context, f Frame) (res Frame) {
	res = Frame{T: TypeRes, ID: f.ID}
	defer func() {
		if r := recover(); r != nil {
			res.Status = http.StatusInternalServerError
			res.Header = map[string]string{"Content-Type": "application/json"}
			res.Body = []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"erro interno no celular"}}`)
		}
	}()
	rctx, cancel := context.WithTimeout(ctx, 110*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(rctx, f.Method, "http://celular"+f.Path, strings.NewReader(string(f.Body)))
	for k, v := range f.Header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	c.Handler.ServeHTTP(rec, req)
	res.Status = rec.Code
	res.Header = PickHeaders(rec.Header(), ForwardResponseHeaders)
	res.Body = rec.Body.Bytes()
	return res
}

func readFrame(ctx context.Context, conn *websocket.Conn) (Frame, error) {
	var f Frame
	_, b, err := conn.Read(ctx)
	if err != nil {
		return f, err
	}
	err = json.Unmarshal(b, &f)
	return f, err
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
