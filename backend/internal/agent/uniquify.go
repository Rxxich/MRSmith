package agent

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// uniquify gives a site template its own fingerprints, the idea of
// uniquify-theme.sh from the template repository done safely in Go: the
// template's own CSS classes, ids and custom properties get new names in
// HTML and CSS, random comments change sizes and hashes, and the generator
// meta tag goes. Names that JavaScript mentions are left alone, so the
// page scripts keep working; text, tags and links are not touched.

const maxUniqFile = 4 << 20

var (
	cssCommentRe  = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssVarDeclRe  = regexp.MustCompile(`(--[A-Za-z_][\w-]*)\s*:`)
	selectorTokRe = regexp.MustCompile(`([.#])(-?[A-Za-z_][\w-]*)`)
	styleBlockRe  = regexp.MustCompile(`(?is)(<style\b[^>]*>)(.*?)(</style>)`)
	scriptBlockRe = regexp.MustCompile(`(?is)<script\b[^>]*>(.*?)</script>`)
	attrRe        = regexp.MustCompile(`(?i)(\s)(class|id|for|aria-labelledby|aria-describedby|aria-controls|href|style)(\s*=\s*)("([^"]*)"|'([^']*)')`)
	generatorRe   = regexp.MustCompile(`(?i)<meta\s+[^>]*name\s*=\s*["']generator["'][^>]*>\s*`)
	headOpenRe    = regexp.MustCompile(`(?i)<head\b[^>]*>`)
	bodyCloseRe   = regexp.MustCompile(`(?i)</body\s*>`)
	wordRe        = regexp.MustCompile(`[A-Za-z_][\w-]*`)
)

// reservedNames look like tags or common words: JavaScript may select them.
var reservedNames = map[string]bool{}

func init() {
	for _, n := range strings.Fields(`html head body main header footer nav section article aside div span p a img ul ol li
		table tr td th form input button select option textarea label code pre svg path video audio canvas iframe
		h1 h2 h3 h4 h5 h6 active open show hide hidden visible disabled selected checked current is-active js
		container row col dark light`) {
		reservedNames[n] = true
	}
}

type uniqFile struct {
	path string
	text string
	kind string // html, css, js
}

// preludes returns the selector parts of CSS (before each "{"), skipping
// at-rules, with their offsets.
func preludes(css string) [][2]int {
	var out [][2]int
	start := 0
	for i := 0; i < len(css); i++ {
		switch css[i] {
		case '{':
			p := strings.TrimSpace(css[start:i])
			if p != "" && !strings.HasPrefix(p, "@") {
				out = append(out, [2]int{start, i})
			}
			start = i + 1
		case '}', ';':
			start = i + 1
		}
	}
	return out
}

func uniqName(key []byte, prefix, name string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(name))
	return prefix + hex.EncodeToString(m.Sum(nil))[:7]
}

// replaceBounded replaces whole tokens: the next byte must not continue a name.
func replaceBounded(s, old, repl string) string {
	if !strings.Contains(s, old) {
		return s
	}
	var b strings.Builder
	for {
		i := strings.Index(s, old)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		end := i + len(old)
		cont := end < len(s) && (isNameByte(s[end]))
		before := i > 0 && isNameByte(s[i-1]) && old[0] != '.' && old[0] != '#' && old[0] != '-'
		b.WriteString(s[:i])
		if cont || before {
			b.WriteString(old)
		} else {
			b.WriteString(repl)
		}
		s = s[end:]
	}
}

func isNameByte(c byte) bool {
	return c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// outsideBrackets applies fn to the parts of a selector outside attribute
// selectors ([href$=".pdf"] must keep its text).
func outsideBrackets(sel string, fn func(string) string) string {
	var b strings.Builder
	depth, start := 0, 0
	for i := 0; i < len(sel); i++ {
		switch sel[i] {
		case '[':
			if depth == 0 {
				b.WriteString(fn(sel[start:i]))
				start = i
			}
			depth++
		case ']':
			if depth > 0 {
				depth--
				if depth == 0 {
					b.WriteString(sel[start : i+1])
					start = i + 1
				}
			}
		}
	}
	if depth == 0 {
		b.WriteString(fn(sel[start:]))
	} else {
		b.WriteString(sel[start:])
	}
	return b.String()
}

// renameSelectors renames .class and #id in the selector parts of CSS.
func renameSelectors(css string, names map[string]string) string {
	var b strings.Builder
	last := 0
	for _, p := range preludes(css) {
		b.WriteString(css[last:p[0]])
		b.WriteString(outsideBrackets(css[p[0]:p[1]], func(part string) string {
			return selectorTokRe.ReplaceAllStringFunc(part, func(m string) string {
				if n, ok := names[m[1:]]; ok {
					return m[:1] + n
				}
				return m
			})
		}))
		last = p[1]
	}
	b.WriteString(css[last:])
	return b.String()
}

func renameVars(s string, vars map[string]string) string {
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	// Longer names first: --a-b before --a.
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		s = replaceBounded(s, k, vars[k])
	}
	return s
}

func renameCSS(css string, names, vars map[string]string) string {
	return renameVars(renameSelectors(css, names), vars)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// uniquifySite rewrites the template in dir and returns how many names it
// changed.
func uniquifySite(dir string) (int, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return 0, err
	}
	var files []*uniqFile
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		kind := map[string]string{".html": "html", ".htm": "html", ".css": "css", ".js": "js"}[strings.ToLower(filepath.Ext(p))]
		if kind == "" {
			return nil
		}
		if fi, err := d.Info(); err != nil || fi.Size() > maxUniqFile {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files = append(files, &uniqFile{path: p, text: string(raw), kind: kind})
		return nil
	})
	if err != nil {
		return 0, err
	}

	// What the template declares, and what its scripts mention.
	var css, js strings.Builder
	for _, f := range files {
		switch f.kind {
		case "css":
			css.WriteString(f.text + "\n")
		case "js":
			js.WriteString(f.text + "\n")
		case "html":
			for _, m := range styleBlockRe.FindAllStringSubmatch(f.text, -1) {
				css.WriteString(m[2] + "\n")
			}
			for _, m := range scriptBlockRe.FindAllStringSubmatch(f.text, -1) {
				js.WriteString(m[1] + "\n")
			}
		}
	}
	allCSS := cssCommentRe.ReplaceAllString(css.String(), "")
	inJS := map[string]bool{}
	for _, w := range wordRe.FindAllString(js.String(), -1) {
		inJS[w] = true
	}
	names := map[string]string{}
	for _, p := range preludes(allCSS) {
		outsideBrackets(allCSS[p[0]:p[1]], func(part string) string {
			for _, m := range selectorTokRe.FindAllStringSubmatch(part, -1) {
				n := m[2]
				if reservedNames[strings.ToLower(n)] || inJS[n] || strings.HasPrefix(n, "-") {
					continue
				}
				names[n] = uniqName(key, "u", n)
			}
			return part
		})
	}
	vars := map[string]string{}
	for _, m := range cssVarDeclRe.FindAllStringSubmatch(allCSS, -1) {
		v := m[1]
		if inJS[strings.TrimPrefix(v, "--")] || inJS[v] {
			continue
		}
		vars[v] = "--" + uniqName(key, "v", v)
	}

	for _, f := range files {
		switch f.kind {
		case "css":
			f.text = "/* " + randomHex(6) + " */\n" + renameCSS(cssCommentRe.ReplaceAllString(f.text, ""), names, vars) + strings.Repeat("\n", 1+int(key[0]%3))
		case "js":
			f.text = "/* " + randomHex(6) + " */\n" + f.text
		case "html":
			t := generatorRe.ReplaceAllString(f.text, "")
			t = styleBlockRe.ReplaceAllStringFunc(t, func(m string) string {
				p := styleBlockRe.FindStringSubmatch(m)
				return p[1] + renameCSS(cssCommentRe.ReplaceAllString(p[2], ""), names, vars) + p[3]
			})
			t = attrRe.ReplaceAllStringFunc(t, func(m string) string {
				p := attrRe.FindStringSubmatch(m)
				val, q := p[5], `"`
				if strings.HasPrefix(p[4], "'") {
					val, q = p[6], "'"
				}
				attr := strings.ToLower(p[2])
				switch attr {
				case "style":
					val = renameVars(val, vars)
				case "href":
					if strings.HasPrefix(val, "#") {
						if n, ok := names[val[1:]]; ok {
							val = "#" + n
						}
					}
				default:
					parts := strings.Fields(val)
					for i, w := range parts {
						if n, ok := names[w]; ok {
							parts[i] = n
						}
					}
					val = strings.Join(parts, " ")
				}
				return p[1] + p[2] + p[3] + q + val + q
			})
			mark := "<!-- " + randomHex(8) + " -->"
			if loc := headOpenRe.FindStringIndex(t); loc != nil {
				t = t[:loc[1]] + "\n" + mark + t[loc[1]:]
			}
			if loc := bodyCloseRe.FindStringIndex(t); loc != nil {
				t = t[:loc[0]] + "<!-- " + randomHex(8) + " -->\n" + t[loc[0]:]
			}
			f.text = t
		}
		if err := os.WriteFile(f.path, []byte(f.text), 0o644); err != nil {
			return 0, err
		}
	}
	return len(names) + len(vars), nil
}
