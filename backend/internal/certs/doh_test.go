package certs

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDoHHasTXT(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "_acme-challenge.example.com" || r.URL.Query().Get("type") != "TXT" {
			w.Write([]byte(`{"Status":3}`))
			return
		}
		w.Write([]byte(`{"Status":0,"Answer":[{"type":5,"data":"x"},{"type":16,"data":"\"abc\" \"def\""}]}`))
	}))
	defer srv.Close()
	if !dohHasTXT(srv.Client(), srv.URL, "_acme-challenge.example.com.", "abcdef") {
		t.Fatal("a value in pieces must be found")
	}
	if dohHasTXT(srv.Client(), srv.URL, "_acme-challenge.example.com.", "other") || dohHasTXT(srv.Client(), srv.URL, "_acme-challenge.example.org.", "abcdef") {
		t.Fatal("another value or name must not pass")
	}
}
