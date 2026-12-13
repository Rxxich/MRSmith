package server

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"mrsmith/internal/apperr"
)

// Small text files in storage can be edited right in the panel: icons
// (svg), configs (json, yaml), lists (txt, list, conf). A syntax error is
// caught before the file is replaced, so a typo does not break a client
// that reads it.

// MaxTextEdit caps the size of a file that opens in the editor.
const MaxTextEdit = 1 << 20

var textEditable = map[string]string{
	".txt": "", ".list": "", ".conf": "", ".ini": "", ".md": "", ".csv": "", ".css": "",
	".json": "json", ".yaml": "yaml", ".yml": "yaml", ".svg": "xml", ".xml": "xml",
}

// TextEditable reports whether a file of this name opens in the editor.
func TextEditable(key string) bool {
	_, ok := textEditable[strings.ToLower(path.Ext(key))]
	return ok
}

func (s *Server) handleSaveText(w http.ResponseWriter, r *http.Request) error {
	bucket, key := r.PathValue("name"), r.URL.Query().Get("key")
	if err := s.st.Writable(bucket); err != nil {
		return err
	}
	var in struct {
		Content string `json:"content"`
		// SHA256 is the version the editor opened; a file changed since
		// is not overwritten.
		SHA256 string `json:"sha256"`
	}
	if err := decodeJSON(w, r, &in, MaxTextEdit*2); err != nil {
		return err
	}
	o, err := s.st.Object(bucket, key)
	if err != nil {
		return err
	}
	if !TextEditable(o.Key) {
		return badRequest("в панели можно править только текстовые файлы: svg, json, yaml, txt, list, conf, ini, md, csv, css, xml")
	}
	if o.Size > MaxTextEdit || len(in.Content) > MaxTextEdit {
		return badRequest("файл больше 1 МБ: такой удобнее поправить у себя и загрузить заново")
	}
	if in.SHA256 != "" && in.SHA256 != o.SHA256 {
		return apperr.Conflict("файл изменился, пока был открыт редактор: откройте его заново, чтобы не затереть чужие правки")
	}
	if !utf8.ValidString(in.Content) {
		return badRequest("текст не в UTF-8")
	}
	if err := checkSyntax(textEditable[strings.ToLower(path.Ext(o.Key))], in.Content); err != nil {
		return err
	}
	saved, err := s.st.Put(bucket, o.Key, strings.NewReader(in.Content), o.ContentType)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, saved)
	return nil
}

// checkSyntax refuses a file its readers would choke on.
func checkSyntax(kind, text string) error {
	switch kind {
	case "json":
		if strings.TrimSpace(text) == "" {
			return badRequest("JSON пустой")
		}
		var v any
		dec := json.NewDecoder(strings.NewReader(text))
		if err := dec.Decode(&v); err != nil {
			return apperr.Bad("ошибка в JSON: %s", jsonWhere(text, err))
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return badRequest("ошибка в JSON: после значения идёт лишний текст")
		}
	case "yaml":
		dec := yaml.NewDecoder(strings.NewReader(text))
		for {
			var v any
			err := dec.Decode(&v)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return apperr.Bad("ошибка в YAML: %s", parserText(strings.TrimPrefix(err.Error(), "yaml: ")))
			}
		}
	case "xml":
		dec := xml.NewDecoder(bytes.NewReader([]byte(text)))
		dec.Strict = true
		root := false
		for {
			tok, err := dec.Token()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return apperr.Bad("ошибка в разметке: %s", parserText(strings.TrimPrefix(err.Error(), "XML syntax error on ")))
			}
			if _, ok := tok.(xml.StartElement); ok {
				root = true
			}
		}
		if !root {
			return badRequest("в файле нет ни одного тега")
		}
	}
	return nil
}

// jsonWhere turns a decoder error into "строка N: ...".
func jsonWhere(text string, err error) string {
	var se *json.SyntaxError
	var te *json.UnmarshalTypeError
	off := int64(-1)
	switch {
	case errors.As(err, &se):
		off = se.Offset
	case errors.As(err, &te):
		off = te.Offset
	}
	msg := strings.TrimPrefix(err.Error(), "json: ")
	if errors.Is(err, io.ErrUnexpectedEOF) {
		msg = "файл обрывается: не закрыта скобка или кавычка"
	}
	if off < 0 || off > int64(len(text)) {
		return msg
	}
	line := 1 + strings.Count(text[:off], "\n")
	return fmt.Sprintf("строка %d: %s", line, msg)
}

var (
	lineRe   = regexp.MustCompile(`^line (\d+):\s*`)
	closedRe = regexp.MustCompile(`element <([^>]+)> closed by </([^>]+)>`)
)

// parserText turns the parsers' most common English messages into Russian
// and keeps the rest as they are.
func parserText(msg string) string {
	msg = lineRe.ReplaceAllString(msg, "строка $1: ")
	msg = closedRe.ReplaceAllString(msg, "тег <$1> закрыт тегом </$2>")
	for from, to := range map[string]string{
		"unexpected EOF":                                 "файл обрывается: не закрыт тег, кавычка или скобка",
		"did not find expected key":                      "не найден ожидаемый ключ, проверьте отступы",
		"did not find expected '-' indicator":            "ожидался элемент списка «-», проверьте отступы",
		"mapping values are not allowed in this context": "двоеточие в неожиданном месте, проверьте отступы и кавычки",
		"found character that cannot start any token":    "символ, с которого не может начинаться значение (например, табуляция)",
	} {
		msg = strings.ReplaceAll(msg, from, to)
	}
	return msg
}
