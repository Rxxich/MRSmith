package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func frame(stream byte, s string) []byte {
	b := []byte{stream, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(b[4:], uint32(len(s)))
	return append(b, s...)
}

type dockerFake map[string]string

func (d dockerFake) RoundTrip(r *http.Request) (*http.Response, error) {
	body, ok := d[r.URL.Path]
	code := http.StatusOK
	if !ok {
		body, code = `{"message":"no such container"}`, http.StatusNotFound
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}

func TestDockerContainers(t *testing.T) {
	log := bytes.Join([][]byte{
		frame(1, "2026-12-22T10:00:00.000000001Z first\n2026-12-22T10:00:01Z sec"),
		frame(2, "2026-12-22T10:00:02Z \x1b[31mbad\x1b[0m\n"),
		frame(1, "ond\n2026-12-22T10:00:03Z tail"),
	}, nil)
	old := dockerHTTP
	defer func() { dockerHTTP = old }()
	dockerHTTP = &http.Client{Transport: dockerFake{
		"/containers/json": `[{"Id":"b1","Names":["/zeta"],"Image":"z:1","State":"exited","Status":"Exited (0) 2 days ago"},
			{"Id":"a1","Names":["/remnanode"],"Image":"remnawave/node:latest","State":"running","Status":"Up 3 days"}]`,
		"/containers/a1/stats": `{"cpu_stats":{"cpu_usage":{"total_usage":3000},"system_cpu_usage":20000,"online_cpus":2},
			"precpu_stats":{"cpu_usage":{"total_usage":1000},"system_cpu_usage":10000},
			"memory_stats":{"usage":900,"stats":{"inactive_file":300}}}`,
		"/containers/a1/json": `{"Config":{"Tty":false}}`,
		"/containers/a1/logs": string(log),
	}}
	ctx := context.Background()
	list, err := listContainers(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if c := list[0]; c.Name != "remnanode" || c.Role != "node" || c.CPU != 40 || c.Mem != 600 {
		t.Fatalf("the node goes first, with its load: %+v", c)
	}
	lines, err := containerLog(ctx, nodeproto.Query{Container: "remnanode"})
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, l := range lines {
		got += fmt.Sprintf("%v %s|", l.Err, l.Text)
	}
	if got != "false first|true bad|false second|false tail|" {
		t.Fatalf("log: %s", got)
	}
	since, _ := time.Parse(time.RFC3339, "2026-12-22T10:00:02Z")
	if lines, _ := containerLog(ctx, nodeproto.Query{Container: "remnanode", Since: since}); len(lines) != 1 || lines[0].Text != "tail" {
		t.Fatalf("after a moment: %+v", lines)
	}
	if _, err := containerLog(ctx, nodeproto.Query{Container: "../x"}); err == nil {
		t.Fatal("only containers Docker lists")
	}
}
