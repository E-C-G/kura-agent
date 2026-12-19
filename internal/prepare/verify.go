package prepare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/execx"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Contrôles du test de restauration (kura-agent verify) qui passent par un outil du
// poste : chacun lancé par son chemin absolu, vérifié par CheckTool, environnement
// réduit, dossier de travail dans le dossier du test. Le fichier contrôlé est une copie
// téléchargée du bucket, jamais l'original.

// ErrToolMissing : l'outil du contrôle n'est pas déclaré dans tools, ou absent du poste.
var ErrToolMissing = errors.New("outil de contrôle absent")

// PGRestorePath : pg_restore, voisin de tools.pg_dump.
func PGRestorePath(cfg *config.Config) string {
	if cfg.Tools.PgDump == "" {
		return ""
	}
	name := "pg_restore"
	if strings.HasSuffix(strings.ToLower(cfg.Tools.PgDump), ".exe") || runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(cfg.Tools.PgDump), name)
}

// VerifyPGDump relit la table des matières d'un export PostgreSQL (pg_restore --list) :
// l'export est rechargeable. La liste elle-même n'est pas gardée (noms d'objets).
func VerifyPGDump(ctx context.Context, r Runner, cfg *config.Config, path, workDir string, log io.Writer) error {
	tool := PGRestorePath(cfg)
	if tool == "" {
		return fmt.Errorf("tools.pg_dump absent : %w", ErrToolMissing)
	}
	if err := checkToolFile(tool); err != nil {
		return fmt.Errorf("%w : %v", ErrToolMissing, err)
	}
	code, err := r.RunSpec(ctx, execx.Spec{Name: tool, Args: []string{"--list", path}, Env: toolEnv(workDir), Dir: workDir,
		Out: io.Discard, ErrOut: log})
	if err != nil {
		return fmt.Errorf("lancement de pg_restore : %w", err)
	}
	if code != 0 {
		return fmt.Errorf("pg_restore --list a échoué (code %d) : table des matières illisible", code)
	}
	return nil
}

// Verify7Zip relit une archive par 7-Zip (7z t) quand tools.zip est 7-Zip ; tested est
// faux sinon (Info-ZIP : la relecture de l'agent suffit).
func Verify7Zip(ctx context.Context, r Runner, cfg *config.Config, path, workDir string, log io.Writer) (tested bool, err error) {
	if cfg.Tools.Zip == "" || config.ZipFlavor(cfg.Tools.Zip) != config.Zip7Zip {
		return false, nil
	}
	if err := checkToolFile(cfg.Tools.Zip); err != nil {
		return false, fmt.Errorf("%w : %v", ErrToolMissing, err)
	}
	code, err := r.RunSpec(ctx, execx.Spec{Name: cfg.Tools.Zip, Args: []string{"t", "-bd", "--", path}, Env: toolEnv(workDir),
		Dir: workDir, Out: log})
	if err != nil {
		return true, fmt.Errorf("lancement de 7-Zip : %w", err)
	}
	if code != 0 {
		return true, fmt.Errorf("7z t a échoué (code %d) : archive illisible", code)
	}
	return true, nil
}

// VerifySQLServer fait contrôler une sauvegarde SQL Server par le serveur (RESTORE
// VERIFYONLY … WITH CHECKSUM, par tools.sqlcmd). Le compte du service reçoit le droit
// sur le seul dossier du fichier, retiré aussitôt après (comme à l'export).
func VerifySQLServer(ctx context.Context, r Runner, cfg *config.Config, p config.Prepare, path, workDir string,
	secret func(string) (string, error), log io.Writer) error {
	if cfg.Tools.SQLCmd == "" {
		return fmt.Errorf("tools.sqlcmd absent : %w", ErrToolMissing)
	}
	run := &dbRun{p: p, d: Deps{Exec: r, StagingDir: workDir, Out: log}, cfg: cfg}
	if p.Password != "" {
		if secret == nil {
			return errors.New("password : coffre des secrets indisponible")
		}
		v, err := secret(p.Password)
		if err != nil {
			return fmt.Errorf("password (%s) : %w", p.Password, err)
		}
		run.password = v
	}
	e := &msEngine{dbRun: run, sqlcmd: cfg.Tools.SQLCmd}
	if _, err := e.check(ctx); err != nil {
		return fmt.Errorf("%w : %v", ErrToolMissing, err)
	}
	revoke, err := grantSQLService(p.Instance, e.dir(path))
	if err != nil {
		return fmt.Errorf("droit de lecture du service SQL Server : %w", err)
	}
	defer func() {
		if rerr := revoke(); rerr != nil {
			fmt.Fprintf(log, "droits du dossier de test non rétablis après SQL Server : %v\n", rerr)
		}
	}()
	q := fmt.Sprintf("RESTORE VERIFYONLY FROM DISK = %s WITH CHECKSUM;", msString(path))
	code, err := r.RunSpec(ctx, e.toolSpec(e.sqlcmd, e.conn(q), e.env()...))
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("RESTORE VERIFYONLY a échoué (code %d) : SQL Server refuse la sauvegarde", code)
	}
	return nil
}

// GPGVerifier contrôle des chiffrés gpg avec le trousseau des clés déclarées de la
// préparation (clés publiques seules) : gpg --list-packets, un paquet de chiffrement
// par clé déclarée et aucun autre. Le contenu n'est jamais déchiffré.
type GPGVerifier struct{ g *gpgRun }

// NewGPGVerifier monte le trousseau de p dans workDir ; Close l'efface.
func NewGPGVerifier(ctx context.Context, r Runner, cfg *config.Config, p config.Prepare, workDir string, log io.Writer) (*GPGVerifier, error) {
	if cfg.Tools.GPG == "" {
		return nil, fmt.Errorf("tools.gpg absent : %w", ErrToolMissing)
	}
	if _, err := CheckGPG(ctx, r, cfg.Tools.GPG); err != nil {
		return nil, fmt.Errorf("%w : %v", ErrToolMissing, err)
	}
	g := &gpgRun{gpg: cfg.Tools.GPG, home: filepath.Join(workDir, p.ID+".gnupg"), now: time.Now(),
		d: Deps{Exec: r, StagingDir: workDir, Out: log}, log: slog.New(slog.NewTextHandler(log, nil))}
	if err := g.keyring(ctx, cfg.RecipientsOf(p)); err != nil {
		g.close()
		return nil, fmt.Errorf("%w : trousseau : %v", ErrToolMissing, err)
	}
	return &GPGVerifier{g: g}, nil
}

// Check contrôle les paquets de chiffrement d'un fichier.
func (v *GPGVerifier) Check(ctx context.Context, path string) error {
	return v.g.checkPackets(ctx, path)
}

// Close arrête les démons éventuels et efface le trousseau.
func (v *GPGVerifier) Close() { v.g.close() }
