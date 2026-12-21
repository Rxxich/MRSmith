package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestUniquifySite(t *testing.T) {
	dir := t.TempDir()
	html := `<!doctype html><html><head><meta name="generator" content="ThemeForge 2.1"><title>Shop</title>
<style>.hero-title{color:var(--brand)} #promo{margin:0}</style></head>
<body><div class="hero hero-title" id="promo" style="color: var(--brand)"><a href="#promo">Акция</a>
<label for="promo">hero</label><nav class="menu toggle">Меню</nav><span class="unknown">текст hero</span></div>
<script>document.querySelector('.toggle').addEventListener('click',()=>{})</script></body></html>`
	css := `/* ThemeForge signature */
:root{--brand:#e33;--brand-dark:#a00}
.hero{background:var(--brand-dark)}
.hero .menu, nav.menu:hover{display:flex}
a[href$=".pdf"]{color:red}
@media (min-width: 40.5em){ .hero{padding:2em} }
@keyframes spin{from{opacity:0}to{opacity:1}}
.toggle{cursor:pointer}`
	js := `const el = document.getElementById('promo2'); el.dataset.x = 'menu-open'`
	os.WriteFile(filepath.Join(dir, "index.html"), []byte(html), 0o644)
	os.MkdirAll(filepath.Join(dir, "css"), 0o755)
	os.WriteFile(filepath.Join(dir, "css/app.css"), []byte(css), 0o644)
	os.WriteFile(filepath.Join(dir, "app.js"), []byte(js), 0o644)

	n, err := uniquifySite(dir)
	if err != nil || n == 0 {
		t.Fatalf("uniquify: %d %v", n, err)
	}
	out := func(p string) string { b, _ := os.ReadFile(filepath.Join(dir, p)); return string(b) }
	h, c := out("index.html"), out("css/app.css")

	if strings.Contains(h, "generator") || strings.Contains(c, "ThemeForge") {
		t.Error("signatures stayed")
	}
	// own names are renamed the same way everywhere
	hero := regexp.MustCompile(`class="(u[0-9a-f]{7}) (u[0-9a-f]{7})" id="(u[0-9a-f]{7})"`).FindStringSubmatch(h)
	if hero == nil {
		t.Fatalf("hero div not renamed:\n%s", h)
	}
	if !strings.Contains(c, "."+hero[1]+"{") || !strings.Contains(h, "."+hero[2]+"{") || !strings.Contains(h, `href="#`+hero[3]+`"`) || !strings.Contains(h, `for="`+hero[3]+`"`) {
		t.Errorf("names not consistent:\n%s\n%s", h, c)
	}
	if strings.Contains(c, "--brand") || strings.Contains(h, "var(--brand)") {
		t.Errorf("custom properties stayed:\n%s", c)
	}
	// what JavaScript mentions, text, tags, attribute selectors and keyframes stay
	for _, keep := range []string{`.toggle{cursor:pointer}`, `'.toggle'`, `текст hero`, `>hero</label>`, `a[href$=".pdf"]`, `@keyframes spin`, `40.5em`, `nav.`, `class="unknown"`} {
		if !strings.Contains(h+c+out("app.js"), keep) {
			t.Errorf("lost %q", keep)
		}
	}
	// "menu" is not a word of the script ("menu-open" is another one): renamed
	// the same way in HTML and CSS, with "toggle" next to it kept
	menu := regexp.MustCompile(`class="(u[0-9a-f]{7}) toggle"`).FindStringSubmatch(h)
	if menu == nil || !strings.Contains(c, "nav."+menu[1]+":hover") {
		t.Errorf("menu:\n%s\n%s", h, c)
	}
	// two runs give different names
	dir2 := t.TempDir()
	os.WriteFile(filepath.Join(dir2, "index.html"), []byte(html), 0o644)
	uniquifySite(dir2)
	b2, _ := os.ReadFile(filepath.Join(dir2, "index.html"))
	if string(b2) == h {
		t.Error("two runs gave the same output")
	}
}
