package verify

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/E-C-G/kura-agent/internal/restore"
)

// Faux Wasabi en XML S3 : la liste des versions et la lecture d'une version ; toute
// écriture (PUT, POST, DELETE) est refusée et notée.
func TestVerifyAgainstS3OnlyReads(t *testing.T) {
	b := newBench(t)
	content := map[string]string{"srv01/data/a.txt": "0123456789", "srv01/data/sous/b.txt": "abc"}
	for k, v := range content {
		p := filepath.Join(b.src, filepath.FromSlash(strings.TrimPrefix(k, "srv01/data/")))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(v), 0o644)
		os.Chtimes(p, t0.Add(-1e12), t0.Add(-1e12))
	}
	var mu sync.Mutex
	var methods, writes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		if r.Method != http.MethodGet {
			mu.Lock()
			writes = append(writes, r.Method+" "+r.URL.Path)
			mu.Unlock()
			http.Error(w, "<Error><Code>AccessDenied</Code></Error>", http.StatusForbidden)
			return
		}
		if r.URL.Query().Has("versions") {
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListVersionsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>acme-backup</Name><IsTruncated>false</IsTruncated>`)
			for k, v := range content {
				fmt.Fprintf(w, `<Version><Key>%s</Key><VersionId>v-%s</VersionId><IsLatest>true</IsLatest>
<LastModified>2026-12-13T22:31:00.000Z</LastModified><Size>%d</Size><ETag>&quot;%s&quot;</ETag></Version>`, k, filepath.Base(k), len(v), md5hex([]byte(v)))
			}
			fmt.Fprint(w, `</ListVersionsResult>`)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/acme-backup/")
		v, ok := content[key]
		if !ok || r.URL.Query().Get("versionId") != "v-"+filepath.Base(key) {
			http.Error(w, "<Error><Code>NoSuchVersion</Code></Error>", http.StatusNotFound)
			return
		}
		w.Header().Set("ETag", `"`+md5hex([]byte(v))+`"`)
		fmt.Fprint(w, v)
	}))
	defer srv.Close()
	d := b.deps()
	d.Bucket = func() (Bucket, error) {
		return restoreBucket(srv.URL, srv.Client()), nil
	}
	res, err := Run(context.Background(), b.cfg, Options{}, d)
	if err != nil {
		t.Fatal(err)
	}
	if res.Result != ResultOK || res.Files != 2 || res.Jobs[0].ETagOK != 2 || res.Jobs[0].SourceOK != 2 {
		t.Fatalf("%s %+v", res.Result, res.Jobs[0])
	}
	if len(writes) > 0 {
		t.Fatalf("écritures vers le bucket : %v", writes)
	}
	if len(methods) != 3 {
		t.Errorf("requêtes : %v", methods)
	}
}

func restoreBucket(url string, hc *http.Client) Bucket {
	return restore.NewBucket(url, "eu-central-1", "acme-backup", "AKIDTEST", "secret", hc)
}
