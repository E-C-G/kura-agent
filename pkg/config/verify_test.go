package config

import (
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func TestVerifySection(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	c, err := Parse([]byte(base), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatal(err)
	}
	if s := c.VerifySettings(); s.Configured || s.Every != 0 || s.SampleFiles != 20 || s.MaxBytes != 5*GB || s.Timeout != 2*time.Hour {
		t.Fatalf("sans section : %+v", s)
	}
	c, err = Parse([]byte(base+"verify: {}\n"), LoadOptions{Env: testEnv()})
	if err != nil || c.VerifySettings().Every != 7*24*time.Hour {
		t.Fatalf("section vide : %+v %v", c, err)
	}
	full := base + `verify:
  every: 30d
  sample_files: 0
  max_bytes: 20GB
  jobs: [data]
  timeout: 3h
  certificate: true
  report:
    type: healthchecks
    url: credential:hc-verify
`
	c, err = Parse([]byte(full), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatal(err)
	}
	s := c.VerifySettings()
	if s.Every != 30*24*time.Hour || s.SampleFiles != 0 || s.MaxBytes != 20*GB || s.Timeout != 3*time.Hour || s.Report == nil || len(s.Jobs) != 1 || !s.Certificate {
		t.Fatalf("%+v", s)
	}
	found := false
	for _, r := range c.CredentialRefs() {
		found = found || r.Field == "verify.report.url" && r.Name == "hc-verify"
	}
	if !found {
		t.Errorf("secret de verify.report absent : %+v", c.CredentialRefs())
	}
	c, err = Parse([]byte(base+"verify:\n  every: off\n"), LoadOptions{Env: testEnv()})
	if err != nil || c.VerifySettings().Every != 0 || !c.VerifySettings().Configured {
		t.Fatalf("off : %v", err)
	}
	out, _ := yaml.Marshal(c.Verify)
	if !strings.Contains(string(out), "every: \"off\"") && !strings.Contains(string(out), "every: off") {
		t.Errorf("relu : %s", out)
	}
}

func TestVerifyEveryRange(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	for _, v := range []string{"0d", "91d", "12h", "100d", "36h"} {
		err := parseWith(t, base+"verify:\n  every: "+v+"\n", LoadOptions{})
		if err == nil || !strings.Contains(err.Error(), "verify.every") {
			t.Errorf("every %s : %v", v, err)
		}
	}
	for _, v := range []string{"1d", "7d", "90d", "OFF"} {
		if err := parseWith(t, base+"verify:\n  every: "+v+"\n", LoadOptions{}); err != nil {
			t.Errorf("every %s : %v", v, err)
		}
	}
}

func TestVerifyValidation(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	for y, field := range map[string]string{
		"verify:\n  jobs: [inconnu]\n":                                         "verify.jobs[0]",
		"verify:\n  jobs: [data, data]\n":                                      "verify.jobs[1]",
		"verify:\n  sample_files: -1\n":                                        "verify.sample_files",
		"verify:\n  max_bytes: 0\n":                                            "verify.max_bytes",
		"verify:\n  report: {type: healthchecks, url: http://hc-ping.com/x}\n": "verify.report.url",
		"verify:\n  report: {type: smtp, url: https://x.example.com}\n":        "verify.report.type",
		"verify:\n  frequence: 7d\n":                                           "frequence",
	} {
		err := parseWith(t, base+y, LoadOptions{})
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("%q : %s attendu, reçu %v", y, field, err)
		}
	}
}

// Les jobs chiffrés testés sont signalés : le test n'en relit que la structure.
func TestVerifyWarnsEncryptedJobs(t *testing.T) {
	c := &Config{Jobs: []Job{{ID: "data"}, {ID: "compta", Prepare: "chiffre"}},
		Prepare: []Prepare{{ID: "chiffre", Type: PrepareAge}}, Verify: &Verify{}}
	w := c.Warnings()
	if len(w) != 1 || !strings.Contains(w[0], "compta") || !strings.Contains(w[0], "structure") {
		t.Fatalf("%q", w)
	}
	c.Verify.Jobs = []string{"data"}
	if w := c.Warnings(); len(w) != 0 {
		t.Fatalf("job chiffré non testé : %q", w)
	}
}
