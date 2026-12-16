// Package mobile é a ponte (gomobile bind) entre o app Android e o núcleo em Go.
// Só usa tipos simples (string, bool, error, interface) por exigência do gomobile.
package mobile

import (
	"encoding/json"
	"errors"
	"sync"

	"github.com/lecodaro/muse-wpp/server/core"
)

// Listener é implementado em Kotlin para receber atualizações.
type Listener interface {
	OnStatus(statusJSON string)
	OnLog(line string)
}

var (
	mu  sync.Mutex
	eng *core.Engine
)

var errNotRunning = errors.New("o servidor não está ligado")

// Start liga o servidor. Pode ser chamado de novo sem efeito se já estiver ligado.
func Start(dataDir, relayURL, publicBase, version string, l Listener) error {
	mu.Lock()
	defer mu.Unlock()
	if eng != nil {
		return nil
	}
	e, err := core.Start(core.Options{
		DataDir: dataDir, RelayURL: relayURL, PublicBase: publicBase, Version: version,
		OnStatus: func(s core.Status) {
			if l != nil {
				b, _ := json.Marshal(s)
				l.OnStatus(string(b))
			}
		},
		OnLog: func(line string) {
			if l != nil {
				l.OnLog(line)
			}
		},
	})
	if err != nil {
		return err
	}
	eng = e
	return nil
}

func Stop() {
	mu.Lock()
	defer mu.Unlock()
	if eng != nil {
		eng.Stop()
		eng = nil
	}
}

func IsRunning() bool {
	mu.Lock()
	defer mu.Unlock()
	return eng != nil
}

func get() (*core.Engine, error) {
	mu.Lock()
	defer mu.Unlock()
	if eng == nil {
		return nil, errNotRunning
	}
	return eng, nil
}

// Pair pede o código de pareamento (8 caracteres) para conectar mais um número (com DDI).
func Pair(phone string) (string, error) {
	e, err := get()
	if err != nil {
		return "", err
	}
	return e.Pair(phone)
}

// RemoveAccount desconecta um número (id vem do status) e apaga os dados dele.
func RemoveAccount(id string) error {
	e, err := get()
	if err != nil {
		return err
	}
	return e.RemoveAccount(id)
}

func RegenerateKey() error {
	e, err := get()
	if err != nil {
		return err
	}
	return e.RegenerateKey()
}

// Reconnect deve ser chamado quando a rede do celular muda.
func Reconnect() {
	if e, err := get(); err == nil {
		e.Reconnect()
	}
}

func Status() string {
	e, err := get()
	if err != nil {
		return `{"server":false}`
	}
	return e.StatusJSON()
}

func Logs() string {
	e, err := get()
	if err != nil {
		return ""
	}
	return e.Logs()
}
