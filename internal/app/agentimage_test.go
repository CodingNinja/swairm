package app

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The board shows the images in an agent's tool results: the transcript counts them and /api/agent/image serves
// each by the call's id and its place in the result, from the session file or, when that is gone, the stream log.
// Only real images are served: a page dressed up as one is refused, and so is a place or a call that is not there.
func TestAgentImage(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, "")
	sw(t, d, "", "conduct", "off")
	r, _ := openRepo(d)
	r.register()
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	gif := []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	b64 := base64.StdEncoding.EncodeToString
	image := func(media string, b []byte) string {
		return `{"type":"image","source":{"type":"base64","media_type":"` + media + `","data":"` + b64(b) + `"}}`
	}
	result := func(id, content string) string {
		return `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","content":[` + content + `]}]}}` + "\n"
	}
	wt := filepath.Join(t.TempDir(), "wt.x")
	os.MkdirAll(wt, 0o755)
	log := r.p("agents", "builder-x-1.log")
	write(t, log, `{"type":"system","subtype":"init","cwd":"`+wt+`","session_id":"s1","model":"m"}`+"\n"+
		result("t9", image("image/png", png)))
	writeJSON(r.p("agents", "builder-x-1.json"), Agent{Name: "builder-x-1", Role: "builder", Ticket: "x", Log: log,
		Started: time.Now().Add(-time.Minute), Ended: time.Now()})
	home, _ := os.UserHomeDir()
	session := filepath.Join(home, ".claude", "projects", notAlnum.ReplaceAllString(wt, "-"), "s1.jsonl")
	write(t, session, `{"type":"user","message":{"content":"look at t1"}}`+"\n"+
		result("t1", `{"type":"text","text":"two shots"},`+image("image/png", png)+","+image("image/gif", gif))+
		result("t2", image("image/png", []byte("<html><script>alert(1)</script></html>"))))

	tr, err := r.transcript("builder-x-1", 0, "")
	if err != nil || len(tr.Items) != 3 || tr.Items[1].ID != "t1" || tr.Items[1].Images != 2 || tr.Items[1].Text != "two shots" {
		t.Fatalf("the transcript must count the images of a result: %v %+v", err, tr.Items)
	}
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	get := func(id, n string) (int, string, []byte) {
		resp, err := http.Get(srv.URL + "/api/agent/image?" + url.Values{"repo": {r.Name()}, "name": {"builder-x-1"}, "id": {id}, "n": {n}}.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Content-Type"), b
	}
	if code, typ, b := get("t1", "0"); code != 200 || typ != "image/png" || string(b) != string(png) {
		t.Fatalf("first image: %d %q, %d bytes", code, typ, len(b))
	}
	if code, typ, b := get("t1", "1"); code != 200 || typ != "image/gif" || string(b) != string(gif) {
		t.Fatalf("second image: %d %q, %d bytes", code, typ, len(b))
	}
	if code, typ, b := get("t9", "0"); code != 200 || typ != "image/png" || string(b) != string(png) {
		t.Fatalf("an image only the stream log holds: %d %q, %d bytes", code, typ, len(b))
	}
	for _, bad := range [][2]string{{"t1", "2"}, {"t1", "-1"}, {"t1", "x"}, {"t2", "0"}, {"nope", "0"}, {"", "0"}} {
		if code, typ, _ := get(bad[0], bad[1]); code != 404 {
			t.Fatalf("image %q of call %q must be refused, got %d %q", bad[1], bad[0], code, typ)
		}
	}
	os.Remove(session)
	if code, _, _ := get("t1", "0"); code != 404 {
		t.Fatalf("an image whose session file is gone must be refused, got %d", code)
	}
	if code, _, _ := get("t9", "0"); code != 200 {
		t.Fatalf("the stream log's image must still be served, got %d", code)
	}
}
