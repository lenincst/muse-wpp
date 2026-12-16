package core

import (
	"os"
	"path/filepath"
	"testing"
)

// Quem já usava a versão 1.0 (um número só) não pode perder o pareamento ao atualizar.
func TestMigraSessaoDaVersao1(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"wa.db", "wa.db-wal", "messages.db"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Config{}
	if err := migrateSingleAccount(dir, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Accounts) != 1 || cfg.Accounts[0].ID != "a1" {
		t.Fatalf("contas: %+v", cfg.Accounts)
	}
	for _, f := range []string{"wa.db", "wa.db-wal", "messages.db"} {
		b, err := os.ReadFile(filepath.Join(dir, "contas", "a1", f))
		if err != nil || string(b) != f {
			t.Fatalf("%s não foi movido: %v", f, err)
		}
		if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Fatalf("%s ficou na raiz", f)
		}
	}
	// rodar de novo não faz nada
	if err := migrateSingleAccount(dir, &cfg); err != nil || len(cfg.Accounts) != 1 {
		t.Fatal("segunda migração mexeu nas contas")
	}
}

func TestInstalacaoNovaSemContas(t *testing.T) {
	cfg := Config{}
	if err := migrateSingleAccount(t.TempDir(), &cfg); err != nil || len(cfg.Accounts) != 0 {
		t.Fatalf("instalação nova não deveria criar conta: %+v %v", cfg.Accounts, err)
	}
}

func TestEscolhaDoNumero(t *testing.T) {
	if matchAccount(nil, "123") != nil {
		t.Fatal("número curto demais não pode combinar")
	}
}
