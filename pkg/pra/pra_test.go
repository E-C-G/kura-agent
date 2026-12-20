package pra

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func samplePayload() Payload {
	t0 := time.Date(2026, 12, 14, 3, 12, 0, 0, time.UTC)
	return Payload{Number: "srv01-20261214-0412", IssuedAt: t0.Add(5 * time.Minute), RunID: "verify-2026-12-14_0412",
		Result: ResultOK, Host: "SRV01", Bucket: "acme-srv01", Test: Test{StartedAt: t0, EndedAt: t0.Add(4 * time.Minute)},
		Jobs: []JobCheck{{ID: "data", Result: "ok", Files: 21}}, Versions: Versions{Agent: "0.27.0"}}
}

func TestSignVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	data, err := Sign(samplePayload(), priv)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Verify(data, pub)
	if err != nil {
		t.Fatal(err)
	}
	if p.Number != "srv01-20261214-0412" || p.Jobs[0].Files != 21 {
		t.Fatalf("%+v", p)
	}
	env, _, _ := Parse(data)
	if env.Key != Fingerprint(pub) || len(Digest(env)) != 64 {
		t.Fatalf("clé %s, empreinte %s", env.Key, Digest(env))
	}
	k, err := ParsePublicKey(PublicKeyText(pub))
	if err != nil || !k.Equal(pub) {
		t.Fatalf("clé publique relue : %v", err)
	}
}

// Un octet changé dans payload rend la signature invalide.
func TestTamperedPayloadRejected(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	data, _ := Sign(samplePayload(), priv)
	var env Envelope
	json.Unmarshal(data, &env)
	for i := range env.Payload {
		e := env
		e.Payload = append([]byte(nil), env.Payload...)
		e.Payload[i] ^= 0x01
		out, _ := json.Marshal(e)
		if _, err := Verify(out, pub); err == nil {
			t.Fatalf("octet %d changé : accepté", i)
		}
	}
	// Résultat changé proprement (JSON valide) : signature invalide.
	var p Payload
	json.Unmarshal(env.Payload, &p)
	p.RTO.DurationS = 1
	env.Payload, _ = json.Marshal(p)
	out, _ := json.Marshal(env)
	if _, err := Verify(out, pub); !errors.Is(err, ErrSignature) {
		t.Fatalf("payload refait : %v", err)
	}
}

func TestOtherKeyRejected(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	data, _ := Sign(samplePayload(), priv)
	if _, err := Verify(data, other); !errors.Is(err, ErrKey) {
		t.Fatalf("autre clé : %v", err)
	}
	// Empreinte recopiée, signature d'une autre clé : refusé aussi.
	var env Envelope
	json.Unmarshal(data, &env)
	env.Key = Fingerprint(other)
	out, _ := json.Marshal(env)
	if _, err := Verify(out, other); !errors.Is(err, ErrSignature) {
		t.Fatalf("empreinte recopiée : %v", err)
	}
}

func TestOnlyOKOrPartialSigned(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	for _, r := range []string{"failed", "cancelled", ""} {
		p := samplePayload()
		p.Result = r
		if _, err := Sign(p, priv); err == nil {
			t.Errorf("résultat %q signé", r)
		}
	}
	for _, bad := range [][]byte{nil, []byte("{}"), []byte(`{"format":"kura-pack"}`), []byte(`{"format":"kura-pra","v":2,"alg":"ed25519"}`)} {
		if _, _, err := Parse(bad); err == nil {
			t.Errorf("%s accepté", bad)
		}
	}
}

// Numéro et nom du poste restent sûrs à afficher et à mettre dans un nom de fichier.
func TestNumberAndHostCharset(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	for _, bad := range []func(*Payload){
		func(p *Payload) { p.Number = "../../x" },
		func(p *Payload) { p.Number = "a b" },
		func(p *Payload) { p.Number = ".cache" },
		func(p *Payload) { p.Number = "srv\u202e01" },
		func(p *Payload) { p.Host = "SRV01\nfaux" },
		func(p *Payload) { p.Host = `C:\x` },
	} {
		p := samplePayload()
		bad(&p)
		if _, err := Sign(p, priv); err == nil {
			t.Errorf("accepté : %q / %q", p.Number, p.Host)
		}
	}
	p := samplePayload()
	p.Host = "srv-01.acme.local"
	if _, err := Sign(p, priv); err != nil {
		t.Fatal(err)
	}
}
