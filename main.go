// ipadrop: tiny iOS ad hoc distributor: upload an .ipa, testers open / and get the install prompt.
package main

import (
	"archive/zip"
	"crypto/subtle"
	"encoding/json"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	texttemplate "text/template"
	"time"
)

var (
	dataDir = env("DATA_DIR", "/data")
	token   = os.Getenv("UPLOAD_TOKEN") // required to upload
	baseURL = strings.TrimRight(os.Getenv("BASE_URL"), "/")
	title   = env("SITE_TITLE", "Ad Hoc Builds")
)

type Meta struct {
	Title, BundleID, Version, Build, Notes string
	Uploaded                               time.Time
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	if token == "" {
		log.Fatal("UPLOAD_TOKEN must be set")
	}
	os.MkdirAll(dataDir, 0o755)
	http.HandleFunc("GET /{$}", index)
	http.HandleFunc("GET /manifest.plist", manifest)
	http.HandleFunc("GET /app.ipa", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeFile(w, r, filepath.Join(dataDir, "app.ipa"))
	})
	http.HandleFunc("GET /upload", func(w http.ResponseWriter, r *http.Request) { uploadTpl.Execute(w, map[string]any{"Title": title}) })
	http.HandleFunc("POST /upload", upload)
	addr := ":" + env("PORT", "8080")
	log.Println("listening on", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}

func loadMeta() *Meta {
	b, err := os.ReadFile(filepath.Join(dataDir, "meta.json"))
	if err != nil {
		return nil
	}
	var m Meta
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return &m
}

func base(r *http.Request) string {
	if baseURL != "" {
		return baseURL
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := r.Host
	if h := r.Header.Get("X-Forwarded-Host"); h != "" {
		host = h
	}
	return scheme + "://" + host
}

func index(w http.ResponseWriter, r *http.Request) {
	m := loadMeta()
	data := map[string]any{"Title": title, "M": m}
	if m != nil {
		b := base(r)
		// template.URL: itms-services isn't a scheme html/template trusts by default.
		data["Install"] = template.URL("itms-services://?action=download-manifest&url=" +
			url.QueryEscape(b+"/manifest.plist?v="+m.Uploaded.Format("20060102150405")))
		// iOS silently refuses manifests that aren't served over HTTPS.
		data["NotHTTPS"] = !strings.HasPrefix(b, "https://")
		data["PageURL"] = b + "/"
	}
	indexTpl.Execute(w, data)
}

func manifest(w http.ResponseWriter, r *http.Request) {
	m := loadMeta()
	if m == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	manifestTpl.Execute(w, map[string]any{"M": m, "IPA": base(r) + "/app.ipa?v=" + m.Uploaded.Format("20060102150405")})
}

func upload(w http.ResponseWriter, r *http.Request) {
	t := r.Header.Get("Authorization")
	t = strings.TrimPrefix(t, "Bearer ")
	if t == "" {
		t = r.FormValue("token") // also parses the multipart form (spills to disk)
	}
	if subtle.ConstantTimeCompare([]byte(t), []byte(token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	f, hdr, err := r.FormFile("ipa")
	if err != nil || !strings.HasSuffix(strings.ToLower(hdr.Filename), ".ipa") {
		http.Error(w, "missing .ipa file (field name: ipa)", http.StatusBadRequest)
		return
	}
	defer f.Close()

	tmp, err := os.CreateTemp(dataDir, "upload-*.ipa")
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, f); err != nil {
		tmp.Close()
		http.Error(w, err.Error(), 500)
		return
	}
	tmp.Close()

	info, err := readInfoPlist(tmp.Name())
	if err != nil {
		http.Error(w, "could not read Info.plist from ipa: "+err.Error(), http.StatusBadRequest)
		return
	}
	m := Meta{
		BundleID: info["CFBundleIdentifier"], Version: info["CFBundleShortVersionString"],
		Build: info["CFBundleVersion"], Title: info["CFBundleDisplayName"],
		Notes: r.FormValue("notes"), Uploaded: time.Now().UTC(),
	}
	if m.Title == "" {
		m.Title = info["CFBundleName"]
	}
	if m.BundleID == "" {
		http.Error(w, "no CFBundleIdentifier in Info.plist", http.StatusBadRequest)
		return
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dataDir, "app.ipa")); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	os.WriteFile(filepath.Join(dataDir, "meta.json"), b, 0o644)
	log.Printf("uploaded %s %s (%s) %s", m.Title, m.Version, m.Build, m.BundleID)

	if strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	w.Write([]byte("ok: " + m.Title + " " + m.Version + " (" + m.Build + ") → " + base(r) + "/\n"))
}

var infoPlistRe = regexp.MustCompile(`^Payload/[^/]+\.app/Info\.plist$`)

func readInfoPlist(path string) (map[string]string, error) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	for _, f := range z.File {
		if infoPlistRe.MatchString(f.Name) {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			b, err := io.ReadAll(io.LimitReader(rc, 10<<20))
			if err != nil {
				return nil, err
			}
			return parsePlist(b)
		}
	}
	return nil, os.ErrNotExist
}

// text/template: html/template would escape the <?xml declaration and iOS rejects the manifest.
var manifestTpl = texttemplate.Must(texttemplate.New("m").Parse(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>items</key>
  <array>
    <dict>
      <key>assets</key>
      <array>
        <dict>
          <key>kind</key><string>software-package</string>
          <key>url</key><string>{{.IPA | html}}</string>
        </dict>
      </array>
      <key>metadata</key>
      <dict>
        <key>bundle-identifier</key><string>{{.M.BundleID | html}}</string>
        <key>bundle-version</key><string>{{.M.Version | html}}</string>
        <key>kind</key><string>software</string>
        <key>title</key><string>{{.M.Title | html}}</string>
      </dict>
    </dict>
  </array>
</dict>
</plist>
`))

const css = `<meta name="viewport" content="width=device-width,initial-scale=1"><style>
body{font:16px -apple-system,system-ui,sans-serif;max-width:480px;margin:0 auto;padding:32px 16px;background:#f5f5f7;color:#1d1d1f;text-align:center}
.card{background:#fff;border-radius:16px;padding:24px;margin:16px 0}.meta{color:#6e6e73;font-size:14px}
.btn{display:inline-block;background:#0071e3;color:#fff;padding:12px 28px;border-radius:24px;text-decoration:none;font-weight:600;border:0;font-size:16px;cursor:pointer}
.warn{background:#fff4e5;color:#8a4b00;border-radius:12px;padding:12px;margin:16px 0 0;font-size:15px}
@media(prefers-color-scheme:dark){.warn{background:#3a2a10;color:#ffcc80}}
input{width:100%;box-sizing:border-box;padding:10px;margin:6px 0 14px;border:1px solid #ccc;border-radius:8px;font:inherit}
@media(prefers-color-scheme:dark){body{background:#000;color:#f5f5f7}.card{background:#1c1c1e}input{background:#2c2c2e;color:#fff;border-color:#444}}
</style>`

var indexTpl = template.Must(template.New("i").Parse(`<!doctype html><html><head><meta charset="utf-8">` + css + `<title>{{.Title}}</title></head><body>
<h1>{{.Title}}</h1>
{{with .M}}<div class="card">
  <h2>{{.Title}}</h2>
  <p class="meta">Version {{.Version}} ({{.Build}})<br>{{.Uploaded.Format "2006-01-02 15:04 MST"}}</p>
  {{if .Notes}}<p>{{.Notes}}</p>{{end}}
  <a class="btn" id="install" href="{{$.Install}}">Install</a>
  <p class="meta" id="itunes-hint">Safari will ask “Open this page in iTunes?” — tap <b>Open</b>. That's just the name iOS still gives its installer; you don't need the iTunes app.</p>
  <div id="notsafari" class="warn" hidden>
    <p><b>Open this page in Safari.</b><br>Only Safari can install apps from a link. Chrome, Firefox and in-app browsers (Slack, Gmail, …) can't.</p>
    <button class="btn" id="copy" type="button">Copy link</button>
    <p class="meta">Then paste it into Safari's address bar.</p>
  </div>
  {{if $.NotHTTPS}}<p class="warn">⚠️ This page is served over plain HTTP, so iOS will refuse to install. Put it behind HTTPS, or set BASE_URL to the https:// address.</p>{{end}}
</div>
<p class="meta">Open this page in Safari on a registered device. On iOS 16+, enable Settings → Privacy &amp; Security → Developer Mode.</p>
<script>
var ua = navigator.userAgent;
var ios = /iPhone|iPad|iPod/.test(ua) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
// Non-Safari iOS browsers and in-app web views can't handle itms-services:// links.
var notSafari = ios && (/CriOS|FxiOS|EdgiOS|OPiOS|OPT\/|YaBrowser|DuckDuckGo|GSA\/|FBAN|FBAV|Instagram|Line\/|Slack|LinkedInApp|Snapchat|Twitter/.test(ua) || !/Safari\//.test(ua));
if (notSafari) {
  document.getElementById('install').hidden = true;
  document.getElementById('itunes-hint').hidden = true;
  document.getElementById('notsafari').hidden = false;
  document.getElementById('copy').onclick = function () {
    var u = {{$.PageURL}}, b = this;
    (navigator.clipboard ? navigator.clipboard.writeText(u) : Promise.reject()).then(
      function () { b.textContent = 'Copied ✓'; },
      function () { prompt('Copy this link:', u); });
  };
} else if (ios) {
  // Auto-trigger the install prompt in Safari on iPhone / iPad.
  location.href = document.getElementById('install').href;
}
</script>
{{else}}<div class="card"><p>No build uploaded yet.</p></div>{{end}}
</body></html>`))

var uploadTpl = template.Must(template.New("u").Parse(`<!doctype html><html><head><meta charset="utf-8">` + css + `<title>Upload · {{.Title}}</title></head><body>
<h1>Upload build</h1>
<form class="card" method="post" enctype="multipart/form-data" style="text-align:left">
  <label>.ipa file<input type="file" name="ipa" accept=".ipa" required></label>
  <label>Notes (optional)<input name="notes"></label>
  <label>Upload token<input type="password" name="token" required></label>
  <button class="btn">Upload</button>
</form>
</body></html>`))
