package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"time"

	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/selfupdate"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Codes de sortie de self-update.
const (
	exitUpdateOK      = 0 // à jour (ou mis à jour)
	exitUpdateNewer   = 3 // --check : version plus récente disponible
	exitUpdateRefused = 4 // refusé (droits, sauvegarde en cours, version inférieure…)
	exitUpdateFailed  = 5 // recherche, téléchargement ou vérification en échec, rien n'a été modifié
)

type selfUpdateOut struct {
	Current   string    `json:"current"`
	Channel   string    `json:"channel,omitempty"` // absent : stable
	Waiting   bool      `json:"waiting,omitempty"` // préversion en place, hors du canal suivi
	Latest    string    `json:"latest,omitempty"`
	Newer     bool      `json:"newer"`
	Verified  bool      `json:"verified"`
	Asset     string    `json:"asset,omitempty"`
	SHA256    string    `json:"sha256,omitempty"`
	Published time.Time `json:"published,omitzero"`
	NotesURL  string    `json:"notes_url,omitempty"`
	Error     string    `json:"error,omitempty"`
}

func cmdSelfUpdate(args []string) int {
	return runSelfUpdate(args, os.Stdout, os.Stderr, nil)
}

// newUpdater : remplaçable dans les tests.
var newUpdater = realUpdater

// runSelfUpdate : client injecté par les tests (nil : GitHub).
func runSelfUpdate(args []string, stdout, stderr io.Writer, client *selfupdate.Client) int {
	fs := flag.NewFlagSet("self-update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	check := fs.Bool("check", false, "cherche une version plus récente et vérifie son attestation, sans rien modifier")
	tag := fs.String("version", "", "version visée (vX.Y.Z, vX.Y.Z-beta.N) au lieu de la dernière")
	channelFlag := fs.String("channel", "", "canal pour cette commande (stable, beta, pre-release) au lieu de update.channel")
	asJSON := fs.Bool("json", false, "résultat en JSON")
	cfgPath := fs.String("config", paths.ConfigFile(), "fichier de configuration (pour update.proxy et update.channel)")
	yes := fs.Bool("yes", false, "sans confirmation (obligatoire hors d'un terminal)")
	rollback := fs.Bool("rollback", false, "remet la version d'avant la dernière mise à jour")
	toStable := fs.Bool("to-stable", false, "installe la dernière version stable, même plus ancienne que la version en place")
	finish := fs.Bool("finish", false, "étape interne : lancée par la nouvelle version juste après le remplacement")
	fromTray := fs.Bool("from-tray", false, "lancée par l'icône (après l'invite UAC)")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return 2
	}
	if *finish {
		return finishUpdate(stdout, stderr, *cfgPath)
	}
	if *rollback && (*check || *tag != "" || *channelFlag != "") {
		fmt.Fprintln(stderr, "--rollback ne se combine ni avec --check, ni avec --version, ni avec --channel")
		return 2
	}
	if *toStable && (*rollback || *check || *tag != "" || *channelFlag != "") {
		fmt.Fprintln(stderr, "--to-stable ne se combine ni avec --check, ni avec --version, ni avec --channel, ni avec --rollback")
		return 2
	}
	if *channelFlag != "" && !config.ValidChannel(*channelFlag) {
		fmt.Fprintf(stderr, "--channel : valeur %q inconnue (stable, beta, pre-release)\n", *channelFlag)
		return 2
	}
	proxy, channel := updateSettings(*cfgPath, stderr)
	if *channelFlag != "" {
		channel = *channelFlag
	}
	if client == nil {
		hc, err := selfupdate.NewHTTPClient(proxy)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitUpdateFailed
		}
		client = &selfupdate.Client{HTTP: hc, UserAgent: "kura-agent/" + version}
	}
	if !*check {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		u := newUpdater(client, stdout)
		if *fromTray {
			fmt.Fprintln(stdout, "Mise à jour lancée depuis l'icône.")
		}
		return u.runAndNotify(ctx, updateOptions{tag: *tag, channel: channel, yes: *yes, rollback: *rollback, toStable: *toStable})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := client.Check(ctx, selfupdate.Options{Current: version, Tag: *tag, Channel: channel, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH})
	out := selfUpdateOut{Current: version, Newer: res.Newer, Verified: res.Verified}
	if channel != config.ChannelStable {
		out.Channel = channel
	}
	out.Waiting = err == nil && !res.Newer && selfupdate.Waiting(version, channel)
	if res.Latest.Tag != "" {
		out.Latest, out.Published, out.NotesURL = res.Latest.Version, res.Latest.Published, res.Latest.NotesURL
	}
	if res.Verified {
		out.Asset, out.SHA256 = res.Asset.Name, res.Asset.SHA256
	}
	code := exitUpdateOK
	switch {
	case errors.Is(err, selfupdate.ErrDevVersion):
		out.Error = err.Error()
	case err != nil:
		out.Error = err.Error()
		code = exitUpdateFailed
	case res.Newer:
		code = exitUpdateNewer
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return code
	}
	fmt.Fprintf(stdout, "Version en place  : %s\n", out.Current)
	if out.Channel != "" {
		fmt.Fprintf(stdout, "Canal             : %s\n", out.Channel)
	}
	if out.Latest != "" {
		fmt.Fprintf(stdout, "Dernière version  : %s (publiée le %s)\n", out.Latest, out.Published.Local().Format("02/01/2006"))
	}
	if out.Verified {
		fmt.Fprintf(stdout, "Archive           : %s\n                    attestation de release GitHub vérifiée (sha256 %s)\n", out.Asset, out.SHA256)
	}
	if out.NotesURL != "" {
		fmt.Fprintf(stdout, "Notes de version  : %s\n", out.NotesURL)
	}
	switch {
	case code == exitUpdateFailed:
		fmt.Fprintf(stderr, "Échec : %s\n", out.Error)
	case out.Error != "":
		fmt.Fprintf(stdout, "%s.\n", out.Error)
	case out.Newer:
		fmt.Fprintln(stdout, "Mise à jour disponible.")
	case out.Waiting:
		fmt.Fprintf(stdout, "%s.\n", selfupdate.WaitingText(out.Current, channel))
	default:
		fmt.Fprintln(stdout, "À jour.")
	}
	return code
}

// updateSettings lit update.proxy et update.channel ; fichier absent : ni proxy, ni
// autre canal que stable. Un canal inconnu vaut stable, avec un avertissement.
func updateSettings(path string, stderr io.Writer) (proxy, channel string) {
	u, err := config.ReadUpdate(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", config.ChannelStable
	}
	if err != nil {
		fmt.Fprintf(stderr, "Attention : %s illisible (%v) ; update.proxy et update.channel non appliqués.\n", path, err)
		return "", config.ChannelStable
	}
	channel, known := u.ReleaseChannel()
	if !known {
		fmt.Fprintf(stderr, "Attention : update.channel %q inconnu (stable, beta, pre-release) ; canal stable suivi.\n", u.Channel)
	}
	return u.Proxy, channel
}
