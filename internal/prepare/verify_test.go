package prepare

import (
	"context"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/E-C-G/kura-agent/internal/execx"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// toolsOK : outils de test acceptés par CheckTool (ils ne sont pas à root).
func toolsOK(t *testing.T) {
	old := checkToolFile
	checkToolFile = func(p string) error {
		if !filepath.IsAbs(p) && !strings.HasPrefix(p, `C:\`) {
			t.Errorf("outil sans chemin absolu : %s", p)
		}
		return nil
	}
	t.Cleanup(func() { checkToolFile = old })
}

// toolPaths : chemins absolus de pg_dump, pg_restore et 7z selon le système des tests.
func toolPaths() (pgDump, pgRestore, sevenZip string) {
	if runtime.GOOS == "windows" {
		return `C:\Program Files\PostgreSQL\16\bin\pg_dump.exe`, `C:\Program Files\PostgreSQL\16\bin\pg_restore.exe`, `C:\Program Files\7-Zip\7z.exe`
	}
	return "/usr/lib/postgresql/16/bin/pg_dump", "/usr/lib/postgresql/16/bin/pg_restore", "/usr/bin/7z"
}

func TestVerifyPGDump(t *testing.T) {
	toolsOK(t)
	work := t.TempDir()
	pgDump, pgRestore, _ := toolPaths()
	cfg := &config.Config{Tools: config.Tools{PgDump: pgDump}}
	var got []execx.Spec
	code := 0
	r := runnerFunc(func(_ context.Context, s execx.Spec) (int, error) { got = append(got, s); return code, nil })
	if err := VerifyPGDump(context.Background(), r, cfg, "/x/gestion.dump", work, io.Discard); err != nil {
		t.Fatal(err)
	}
	s := got[0]
	if s.Name != pgRestore || !slices.Equal(s.Args, []string{"--list", "/x/gestion.dump"}) || s.Dir != work {
		t.Fatalf("%+v", s)
	}
	if slices.ContainsFunc(s.Env, func(e string) bool { return strings.HasPrefix(e, "PGPASSWORD") }) {
		t.Error("environnement non réduit")
	}
	code = 1
	if err := VerifyPGDump(context.Background(), r, cfg, "/x/gestion.dump", work, io.Discard); err == nil || strings.Contains(err.Error(), ErrToolMissing.Error()) {
		t.Fatalf("échec de pg_restore : %v", err)
	}
	if err := VerifyPGDump(context.Background(), r, &config.Config{}, "/x/a.dump", work, io.Discard); err == nil {
		t.Fatal("sans tools.pg_dump")
	}
}

func TestVerify7Zip(t *testing.T) {
	toolsOK(t)
	_, _, sevenZip := toolPaths()
	var args []string
	r := runnerFunc(func(_ context.Context, s execx.Spec) (int, error) { args = s.Args; return 0, nil })
	tested, err := Verify7Zip(context.Background(), r, &config.Config{Tools: config.Tools{Zip: sevenZip}}, "/x/a.zip", t.TempDir(), io.Discard)
	if err != nil || !tested || !slices.Equal(args, []string{"t", "-bd", "--", "/x/a.zip"}) {
		t.Fatalf("%v %v %v", tested, err, args)
	}
	if tested, _ := Verify7Zip(context.Background(), r, &config.Config{Tools: config.Tools{Zip: "/usr/bin/zip"}}, "/x/a.zip", t.TempDir(), io.Discard); tested {
		t.Error("Info-ZIP : relecture de l'agent seule")
	}
}

func TestVerifySQLServer(t *testing.T) {
	toolsOK(t)
	granted, revoked := "", 0
	old := grantSQLService
	grantSQLService = func(instance, dir string) (func() error, error) {
		granted = instance + " " + dir
		return func() error { revoked++; return nil }, nil
	}
	t.Cleanup(func() { grantSQLService = old })
	var queries []string
	r := runnerFunc(func(_ context.Context, s execx.Spec) (int, error) {
		if slices.Contains(s.Args, "--version") {
			io.WriteString(s.Out, "sqlcmd: 1.8.2")
			return 0, nil
		}
		queries = append(queries, s.Args[len(s.Args)-1])
		return 0, nil
	})
	cfg := &config.Config{Tools: config.Tools{SQLCmd: `C:\Program Files\sqlcmd\sqlcmd.exe`}}
	p := config.Prepare{ID: "gestion-db", Type: config.PrepareDBExport, Engine: config.EngineSQLServer, Instance: "localhost"}
	err := VerifySQLServer(context.Background(), r, cfg, p, `C:\ProgramData\Kura\verify\v\gestion\G'.bak`, t.TempDir(), nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 1 || queries[0] != `RESTORE VERIFYONLY FROM DISK = N'C:\ProgramData\Kura\verify\v\gestion\G''.bak' WITH CHECKSUM;` {
		t.Fatalf("%q", queries)
	}
	if granted != `localhost C:\ProgramData\Kura\verify\v\gestion` || revoked != 1 {
		t.Fatalf("droits : %q, rendus %d fois", granted, revoked)
	}
}
