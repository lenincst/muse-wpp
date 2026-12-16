package core

import (
	"context"
	"fmt"
	"strings"
)

// Account é um número de WhatsApp conectado neste celular. Cada número tem a
// própria sessão e o próprio histórico, mas todos usam o mesmo link do Muse.
type Account struct {
	ID    string
	WA    Messenger
	Store *MsgStore
}

// Phone devolve o número da conta só com dígitos (vazio se ainda não pareou).
func (a *Account) Phone() string { return digits(a.WA.Status().Phone) }

// Label é o número formatado para mostrar ao Muse, ex.: +5511999999999.
func (a *Account) Label() string {
	if p := a.Phone(); p != "" {
		return "+" + p
	}
	return "(sem número)"
}

// Single facilita usar as ferramentas com um único número (testes).
func Single(wa Messenger, store *MsgStore) func() []*Account {
	acc := []*Account{{ID: "a1", WA: wa, Store: store}}
	return func() []*Account { return acc }
}

// accounts devolve só as contas que já têm número (pareadas em algum momento).
func (t *Tools) accounts() []*Account {
	var out []*Account
	for _, a := range t.Accounts() {
		if a.Phone() != "" {
			out = append(out, a)
		}
	}
	return out
}

func labels(accs []*Account) string {
	var l []string
	for _, a := range accs {
		l = append(l, a.Label())
	}
	return strings.Join(l, ", ")
}

// pick escolhe a conta pelo parâmetro "numero". Vazio só é aceito quando há um
// número só; com mais de um, devolve erro pedindo para escolher.
func (t *Tools) pick(numero, acao string) (*Account, error) {
	accs := t.accounts()
	if len(accs) == 0 {
		return nil, ErrNoAccount
	}
	if strings.TrimSpace(numero) == "" {
		if len(accs) == 1 {
			return accs[0], nil
		}
		return nil, fmt.Errorf("há %d números de WhatsApp conectados (%s). Pergunte à pessoa de qual número quer %s e informe o parâmetro \"numero\"",
			len(accs), labels(accs), acao)
	}
	if a := matchAccount(accs, numero); a != nil {
		return a, nil
	}
	return nil, fmt.Errorf("o número %q não está conectado neste app. Números disponíveis: %s", numero, labels(accs))
}

// matchAccount aceita o número completo ou o final (8 dígitos ou mais).
func matchAccount(accs []*Account, numero string) *Account {
	d := digits(numero)
	if len(d) < 4 {
		return nil
	}
	var found *Account
	for _, a := range accs {
		p := a.Phone()
		if p == d {
			return a
		}
		if len(d) >= 8 && strings.HasSuffix(p, d) {
			if found != nil {
				return nil // ambíguo
			}
			found = a
		}
	}
	return found
}

// scope devolve as contas a consultar numa leitura: a escolhida, ou todas.
func (t *Tools) scope(numero string) ([]*Account, error) {
	if strings.TrimSpace(numero) == "" {
		accs := t.accounts()
		if len(accs) == 0 {
			return nil, ErrNoAccount
		}
		return accs, nil
	}
	a, err := t.pick(numero, "ler")
	if err != nil {
		return nil, err
	}
	return []*Account{a}, nil
}

// findChat procura, quando há vários números e nenhum foi escolhido, em qual
// deles está a conversa pedida.
func (t *Tools) findChat(ctx context.Context, numero, chat string) (*Account, string, error) {
	accs, err := t.scope(numero)
	if err != nil {
		return nil, "", err
	}
	if len(accs) == 1 {
		jid, err := t.resolve(ctx, accs[0], chat, false)
		return accs[0], jid, err
	}
	type hit struct {
		a   *Account
		jid string
	}
	var hits []hit
	var firstErr error
	for _, a := range accs {
		jid, err := t.resolve(ctx, a, chat, false)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if msgs, _ := a.Store.Messages(ctx, jid, 1, 0); len(msgs) > 0 {
			hits = append(hits, hit{a, jid})
		}
	}
	switch len(hits) {
	case 1:
		return hits[0].a, hits[0].jid, nil
	case 0:
		if firstErr != nil {
			return nil, "", firstErr
		}
		return nil, "", fmt.Errorf("não achei mensagens dessa conversa em nenhum dos números (%s)", labels(accs))
	}
	var l []string
	for _, h := range hits {
		l = append(l, h.a.Label())
	}
	return nil, "", fmt.Errorf("essa conversa existe em mais de um número (%s). Informe o parâmetro \"numero\"", strings.Join(l, ", "))
}
