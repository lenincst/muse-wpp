// Package tunnel define o protocolo entre o celular (app Muse WPP) e o relay.
//
// O celular abre um WebSocket de saída para o relay e se apresenta com um
// "hello". Depois disso o relay repassa cada requisição HTTP que o Muse fizer
// para https://<relay>/muse-wpp/mcp/<id> como um quadro "req", e o celular
// devolve um quadro "res" com o mesmo id.
package tunnel

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
)

const (
	TypeHello = "hello"
	TypeOK    = "ok"
	TypeErr   = "err"
	TypeReq   = "req"
	TypeRes   = "res"

	// Limite de tamanho de um quadro (mídia em base64 de até 16 MB cabe).
	MaxFrameBytes = 32 << 20
	MaxBodyBytes  = 24 << 20
)

// Códigos de erro devolvidos no quadro "err".
const (
	ErrCodeBadSecret   = "bad_secret"
	ErrCodeBadHello    = "bad_hello"
	ErrCodeRateLimited = "rate_limited"
)

type Frame struct {
	T  string `json:"t"`
	ID string `json:"id,omitempty"`

	// hello
	Device  string `json:"device,omitempty"`
	Secret  string `json:"secret,omitempty"`
	KeyHash string `json:"key_hash,omitempty"`
	Version string `json:"version,omitempty"`

	// req / res
	Method string            `json:"method,omitempty"`
	Path   string            `json:"path,omitempty"`
	Header map[string]string `json:"header,omitempty"`
	Body   []byte            `json:"body,omitempty"`
	Status int               `json:"status,omitempty"`

	// err
	Code string `json:"code,omitempty"`
	Msg  string `json:"msg,omitempty"`
}

// Cabeçalhos que atravessam o túnel em cada sentido.
var (
	ForwardRequestHeaders  = []string{"Content-Type", "Accept", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-Id", "X-Api-Key", "Authorization"}
	ForwardResponseHeaders = []string{"Content-Type", "Mcp-Session-Id", "Allow"}
)

func PickHeaders(h http.Header, names []string) map[string]string {
	out := map[string]string{}
	for _, n := range names {
		if v := h.Get(n); v != "" {
			out[n] = v
		}
	}
	return out
}

var deviceIDRe = regexp.MustCompile(`^[a-z2-7]{26}$`)

func ValidDeviceID(id string) bool { return deviceIDRe.MatchString(id) }

// NewDeviceID gera um identificador aleatório de 26 caracteres (128 bits).
func NewDeviceID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// NewSecret gera um segredo forte (256 bits) com prefixo legível.
func NewSecret(prefix string) string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

func Hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// HashEqual compara dois hashes em tempo constante.
func HashEqual(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// KeyFromRequest lê a chave do cabeçalho X-API-Key ou Authorization: Bearer.
func KeyFromRequest(h http.Header) string {
	if k := strings.TrimSpace(h.Get("X-Api-Key")); k != "" {
		return k
	}
	if a := strings.TrimSpace(h.Get("Authorization")); len(a) > 7 && strings.EqualFold(a[:7], "bearer ") {
		return strings.TrimSpace(a[7:])
	}
	return ""
}

// KeyFromHeaders faz o mesmo a partir do mapa de cabeçalhos do quadro.
func KeyFromHeaders(m map[string]string) string {
	h := http.Header{}
	for k, v := range m {
		h.Set(k, v)
	}
	return KeyFromRequest(h)
}
