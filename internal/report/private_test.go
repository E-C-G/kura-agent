package report

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/creds"
	"github.com/E-C-G/kura-agent/pkg/config"
)

func TestInternalAddr(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "::1", "10.1.2.3", "172.16.0.9", "192.168.1.1", "169.254.169.254",
		"fe80::1", "fd00::1", "0.0.0.0", "100.64.0.1", "::ffff:10.0.0.1", "224.0.0.1"} {
		if !internalAddr(netip.MustParseAddr(a)) {
			t.Errorf("%s pris pour une adresse publique", a)
		}
	}
	for _, a := range []string{"1.1.1.1", "2606:4700:4700::1111", "185.199.108.153"} {
		if internalAddr(netip.MustParseAddr(a)) {
			t.Errorf("%s pris pour une adresse interne", a)
		}
	}
}

// Sans client fourni (cas réel), le bilan ne part pas vers une adresse interne, sans
// nouvelle tentative ; allow_private l'autorise.
func TestReportRefusesInternalAddress(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	hits := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	store := creds.Store{}
	r := &config.Report{Type: config.ReportHealthchecks, URL: srv.URL + "/ping"}
	slept := 0
	o := Options{Sleep: func(context.Context, time.Duration) error { slept++; return nil }}
	err := Protection(context.Background(), r, store, o, ProtectionEvent{Change: ChangeSuspended, Summary: "x"})
	if !errors.Is(err, errPrivate) || hits != 0 || slept != 0 {
		t.Fatalf("adresse interne : err=%v appels=%d tentatives=%d", err, hits, slept)
	}
	if !strings.Contains(err.Error(), "allow_private") {
		t.Errorf("message : %v", err)
	}
	// allow_private : la connexion se fait (le certificat de test est refusé, mais
	// plus pour l'adresse).
	o.AllowPrivate = true
	err = Protection(context.Background(), r, store, o, ProtectionEvent{Change: ChangeSuspended, Summary: "x"})
	if errors.Is(err, errPrivate) {
		t.Fatalf("allow_private ignoré : %v", err)
	}
}
