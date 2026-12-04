package main

// The viewer: what's here, for people. With {"auth": "nook-login"}, a browser opening the registry's address logs
// in to nook first and arrives with X-Nook-User; install and deploy tokens can open it too. It only reads.
//
//	/                     packages and images, how to install from here, and (logged in) the install tokens
//	/-/web/pkg/NAME       a package: its tags, versions and readme
//	/-/web/image/NAME     an image: its tags and how to pull them
//	POST /-/web/tokens               make an install token (logged in), shown once
//	POST /-/web/tokens/ID/revoke     revoke one (logged in)
//
// Forms are only taken from this site's own pages (Origin), and nook's site cookie is SameSite=Lax.

import (
	"encoding/json"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type pkgRow struct {
	Name, Latest, Owner, Description string
	Versions                         int
	Updated                          time.Time
}

type versionRow struct {
	Version, Tags string
	Published     time.Time
}

type imageRow struct {
	Name, Owner string
	Tags        []string
}

// listPackages reads every package published here, newest change first.
func (s *server) listPackages() []pkgRow {
	var out []pkgRow
	root := filepath.Join(s.dir, "packages")
	filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || e.Name() != "package.json" {
			return nil
		}
		rel, _ := filepath.Rel(root, filepath.Dir(path))
		d, err := s.load(filepath.ToSlash(rel))
		if err != nil || d == nil {
			return nil
		}
		row := pkgRow{Name: d.Name, Latest: d.DistTags["latest"], Owner: d.Owner, Versions: len(d.Versions)}
		for v, t := range d.Time {
			if tm, err := time.Parse(time.RFC3339, t); err == nil && (v == "modified" || tm.After(row.Updated)) {
				row.Updated = tm
			}
		}
		row.Description, _ = manifestField(d, row.Latest, "description")
		out = append(out, row)
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out
}

// listImages reads every image repository, by name.
func (s *server) listImages() []imageRow {
	var out []imageRow
	root := s.ociDir("repos")
	filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || e.Name() != "repo.json" {
			return nil
		}
		rel, _ := filepath.Rel(root, filepath.Dir(path))
		rp, err := s.loadRepo(filepath.ToSlash(rel))
		if err != nil || rp == nil {
			return nil
		}
		row := imageRow{Name: rp.Name, Owner: rp.Owner}
		for t := range rp.Tags {
			row.Tags = append(row.Tags, t)
		}
		sort.Strings(row.Tags)
		out = append(out, row)
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func manifestField(d *doc, version, field string) (string, bool) {
	var m map[string]any
	if raw, ok := d.Versions[version]; !ok || json.Unmarshal(raw, &m) != nil {
		return "", false
	}
	v, ok := m[field].(string)
	return v, ok
}

func (s *server) web(w http.ResponseWriter, r *http.Request, p, user, reader string) {
	base := s.base(r)
	host := strings.TrimPrefix(strings.TrimPrefix(base, "https://"), "http://")
	page := map[string]any{"Host": host, "Base": base, "Scopes": s.cfg.Scopes, "Who": who(r, user, reader), "User": user}
	if r.Method == "POST" {
		s.webTokens(w, r, p, user, page)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		fail(w, 405, "the viewer only reads")
		return
	}
	var tpl string
	switch {
	case p == "/" || p == "":
		page["Packages"], page["Images"], tpl = s.listPackages(), s.listImages(), "index"
		if user != "" {
			page["Tokens"] = s.tokens.list()
		}
	case strings.HasPrefix(p, "/pkg/"):
		name := strings.TrimPrefix(p, "/pkg/")
		d, err := s.load(name)
		if !validName(name) || err != nil || d == nil {
			webNotFound(w, page)
			return
		}
		tags := map[string][]string{}
		for t, v := range d.DistTags {
			tags[v] = append(tags[v], t)
		}
		var versions []versionRow
		for v := range d.Versions {
			t, _ := time.Parse(time.RFC3339, d.Time[v])
			sort.Strings(tags[v])
			versions = append(versions, versionRow{Version: v, Tags: strings.Join(tags[v], ", "), Published: t})
		}
		sort.Slice(versions, func(i, j int) bool { return versions[i].Published.After(versions[j].Published) })
		latest := d.DistTags["latest"]
		page["Name"], page["Owner"], page["Latest"], page["Versions"] = d.Name, d.Owner, latest, versions
		page["Description"], _ = manifestField(d, latest, "description")
		if readme, _ := manifestField(d, latest, "readme"); strings.TrimSpace(readme) != "" {
			page["Readme"] = renderMarkdown(readme)
		}
		page["Scope"] = scopeOf(d.Name)
		tpl = "package"
	case strings.HasPrefix(p, "/image/"):
		name := strings.TrimPrefix(p, "/image/")
		rp, err := s.loadRepo(name)
		if !repoRE.MatchString(name) || err != nil || rp == nil {
			webNotFound(w, page)
			return
		}
		type tagRow struct{ Tag, Digest string }
		var tags []tagRow
		for t, d := range rp.Tags {
			tags = append(tags, tagRow{t, strings.TrimPrefix(d, "sha256:")[:12]})
		}
		sort.Slice(tags, func(i, j int) bool { return tags[i].Tag < tags[j].Tag })
		page["Name"], page["Owner"], page["Tags"] = rp.Name, rp.Owner, tags
		tpl = "image"
	default:
		webNotFound(w, page)
		return
	}
	webRender(w, 200, tpl, page)
}

// who is how the viewer names the one looking.
func who(r *http.Request, user, reader string) string {
	switch {
	case user != "":
		return user
	case reader != "":
		return "install token " + reader
	}
	return r.Header.Get("X-Nook-App") + "'s deploy token"
}

// webTokens makes and revokes install tokens, for someone logged in to nook, from this site's own pages.
func (s *server) webTokens(w http.ResponseWriter, r *http.Request, p, user string, page map[string]any) {
	if user == "" {
		fail(w, 403, "install tokens are made by someone logged in to nook, in the viewer")
		return
	}
	if o, err := url.Parse(r.Header.Get("Origin")); err != nil || o.Host == "" || o.Host != r.Host {
		fail(w, 403, "only from this registry's own pages")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	switch {
	case p == "/tokens":
		tok, it, err := s.tokens.create(r.FormValue("label"), user)
		if err != nil {
			page["Error"] = err.Error()
		} else {
			page["New"], page["NewID"] = tok, it.ID
		}
	case strings.HasPrefix(p, "/tokens/") && strings.HasSuffix(p, "/revoke"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/tokens/"), "/revoke")
		if err := s.tokens.revoke(id); err != nil {
			page["Error"] = "no install token " + id
		} else {
			page["Revoked"] = id
		}
	default:
		fail(w, 404, "not found")
		return
	}
	page["Packages"], page["Images"], page["Tokens"] = s.listPackages(), s.listImages(), s.tokens.list()
	webRender(w, 200, "index", page)
}

func webNotFound(w http.ResponseWriter, page map[string]any) { webRender(w, 404, "missing", page) }

func webRender(w http.ResponseWriter, status int, name string, page map[string]any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if err := webTpl.ExecuteTemplate(w, name, page); err != nil {
		os.Stderr.WriteString("viewer: " + err.Error() + "\n")
	}
}

var webTpl = template.Must(template.New("").Funcs(template.FuncMap{
	"date": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format("Jan 2, 2006")
	},
	"plural": func(n int, one, many string) string {
		if n == 1 {
			return one
		}
		return many
	},
	"join": strings.Join,
	"unix": func(n int64) time.Time { return time.Unix(n, 0) },
}).Parse(`
{{define "head"}}<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.}}</title>
<style>
:root{color-scheme:light dark;--ink:light-dark(#1d1a16,#f2ede4);--soft:light-dark(#6b6258,#a89f93);--line:light-dark(#e4ddd2,#3a352f);--card:light-dark(#fffdf8,#24211d);--bg:light-dark(#f6f1e9,#191714);--link:light-dark(#3b549a,#9db2ef)}
*{box-sizing:border-box}body{margin:0;font:16px/1.5 system-ui,sans-serif;color:var(--ink);background:var(--bg)}
main{max-width:46rem;margin:0 auto;padding:1.25rem 1rem 3rem}a{color:var(--link);text-decoration:none}a:hover{text-decoration:underline}
header{display:flex;justify-content:space-between;align-items:baseline;gap:1rem;flex-wrap:wrap;margin-bottom:1.25rem}
header .home{font-weight:700;font-size:1.25rem;color:var(--ink)}header small{color:var(--soft)}
h1{font-size:1.75rem;line-height:1.2;margin:.25rem 0;word-break:break-word}h2{font-size:1.1rem;margin:2rem 0 .5rem}
.soft{color:var(--soft)}.list{list-style:none;margin:0;padding:0;background:var(--card);border:1px solid var(--line);border-radius:12px;overflow:hidden}
.list li{padding:.75rem 1rem;border-top:1px solid var(--line)}.list li:first-child{border-top:0}
.list .row{display:flex;justify-content:space-between;gap:1rem;align-items:baseline}.list .name{font-weight:600;word-break:break-word}
.list small{display:block;color:var(--soft)}.mono,pre,code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.875rem}
pre{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:.75rem 1rem;overflow-x:auto;white-space:pre}
button{font:inherit;padding:.4rem .9rem;border-radius:8px;border:1px solid var(--line);background:var(--card);color:var(--ink);cursor:pointer;min-height:44px}
.make{display:flex;gap:.5rem;align-items:end;flex-wrap:wrap;margin-top:.75rem}.make label{display:flex;flex-direction:column;gap:.25rem;flex:1;min-width:12rem}
input{font:inherit;padding:.5rem .75rem;border-radius:8px;border:1px solid var(--line);background:var(--card);color:var(--ink);min-height:44px}
.new{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:.75rem 1rem;margin:.75rem 0}.new pre{margin:.5rem 0 0;white-space:pre-wrap;word-break:break-all}
.bad{color:light-dark(#a1281c,#f19a8f)}form{margin:0}
.readme{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:.25rem 1rem;overflow-wrap:anywhere}
.readme h1,.readme h2,.readme h3,.readme h4,.readme h5,.readme h6{margin:1.25rem 0 .5rem;line-height:1.25}.readme h1{font-size:1.5rem}.readme h2{font-size:1.25rem}.readme h3{font-size:1.1rem}.readme h4,.readme h5,.readme h6{font-size:1rem}
.readme pre{background:var(--bg);margin:.75rem 0}.readme :not(pre)>code{background:var(--bg);border:1px solid var(--line);border-radius:4px;padding:0 .25rem}
.readme blockquote{margin:.75rem 0;padding:0 1rem;border-left:3px solid var(--line);color:var(--soft)}.readme hr{border:0;border-top:1px solid var(--line);margin:1.25rem 0}
.readme .table{overflow-x:auto}.readme table{border-collapse:collapse;margin:.75rem 0}.readme th,.readme td{border:1px solid var(--line);padding:.35rem .6rem;text-align:left}
.readme li+li{margin-top:.25rem}.empty{color:var(--soft)}.tag{color:var(--soft);font-size:.875rem}
</style>
<main>{{end}}

{{define "top"}}<header><a class="home" href="/">{{.Host}}</a><small>{{.Who}}</small></header>{{end}}

{{define "install"}}<h2>Installing from here</h2>
<p class="soft">With a token in <span class="mono">NOOK_TOKEN</span>: an install token from this page, which only installs and pulls, or an app's deploy token, which can publish too.</p>
<pre># .npmrc
{{range .Scopes}}{{.}}:registry={{$.Base}}/
{{else}}@your-scope:registry={{$.Base}}/
{{end}}//{{.Host}}/:_authToken=${NOOK_TOKEN}</pre>
<pre>echo "$NOOK_TOKEN" | docker login {{.Host}} -u me --password-stdin</pre>{{end}}

{{define "index"}}{{template "head" "Registry"}}{{template "top" .}}
<h1>Registry</h1>
<h2>Packages</h2>
<ul class="list">{{range .Packages}}
<li><div class="row"><a class="name" href="/-/web/pkg/{{.Name}}">{{.Name}}</a><span class="mono">{{.Latest}}</span></div>
<small>{{if .Description}}{{.Description}} · {{end}}{{.Versions}} {{plural .Versions "version" "versions"}} · {{.Owner}}{{with date .Updated}} · {{.}}{{end}}</small></li>
{{else}}<li class="empty">Nothing published yet.</li>{{end}}</ul>
<h2>Images</h2>
<ul class="list">{{range .Images}}
<li><div class="row"><a class="name" href="/-/web/image/{{.Name}}">{{.Name}}</a><span class="tag">{{len .Tags}} {{plural (len .Tags) "tag" "tags"}}</span></div>
<small>{{.Owner}}{{if .Tags}} · {{join .Tags ", "}}{{end}}</small></li>
{{else}}<li class="empty">No images pushed yet.</li>{{end}}</ul>
{{if .User}}<h2 id="tokens">Install tokens</h2>
<p class="soft">For a laptop or another project's CI: they install and pull, and publish nothing. Anyone logged in here can make one.</p>
{{if .Error}}<p class="bad">{{.Error}}</p>{{end}}
{{if .Revoked}}<p class="soft">Revoked {{.Revoked}}.</p>{{end}}
{{if .New}}<div class="new"><strong>New token {{.NewID}}</strong>: shown once, this registry keeps only its hash.<pre>{{.New}}</pre></div>{{end}}
{{if .Tokens}}<ul class="list">{{range .Tokens}}
<li><div class="row"><span class="name">{{.Label}}</span><form method="post" action="/-/web/tokens/{{.ID}}/revoke"><button>Revoke</button></form></div>
<small><span class="mono">{{.ID}}</span> · made by {{.By}} · {{date (unix .Created)}}{{if .Used}} · last used {{date (unix .Used)}}{{end}}</small></li>
{{end}}</ul>{{end}}
<form class="make" method="post" action="/-/web/tokens"><label>Label <input name="label" maxlength="40" required placeholder="laptop"></label><button>New install token</button></form>
{{end}}
{{template "install" .}}
</main></html>{{end}}

{{define "package"}}{{template "head" .Name}}{{template "top" .}}
<h1>{{.Name}}</h1>
<p class="soft">{{if .Description}}{{.Description}} · {{end}}published by {{.Owner}}</p>
<pre>pnpm add {{.Name}}{{if .Latest}}@{{.Latest}}{{end}}</pre>
<h2>Versions</h2>
<ul class="list">{{range .Versions}}
<li><div class="row"><span class="mono">{{.Version}}</span>{{if .Tags}}<span class="tag">{{.Tags}}</span>{{end}}</div><small>{{date .Published}}</small></li>
{{end}}</ul>
{{if .Readme}}<h2>Readme</h2><div class="readme">{{.Readme}}</div>{{end}}
{{template "install" .}}
</main></html>{{end}}

{{define "image"}}{{template "head" .Name}}{{template "top" .}}
<h1>{{.Name}}</h1>
<p class="soft">pushed by {{.Owner}}</p>
<h2>Tags</h2>
<ul class="list">{{range .Tags}}
<li><div class="row"><span class="mono">{{.Tag}}</span><span class="tag mono">{{.Digest}}</span></div></li>
{{else}}<li class="empty">No tags: pulled by digest only.</li>{{end}}</ul>
{{if .Tags}}{{with index .Tags 0}}<pre>docker pull {{$.Host}}/{{$.Name}}:{{.Tag}}</pre>{{end}}{{end}}
{{template "install" .}}
</main></html>{{end}}

{{define "missing"}}{{template "head" "Not here"}}{{template "top" .}}
<h1>Not here</h1><p><a href="/">Everything in this registry</a></p>
</main></html>{{end}}
`))
