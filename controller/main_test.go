package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestDenialClassification(t *testing.T) {
	for _, test := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("28000"), false},
		{&pgconn.PgError{Code: "28P01"}, false},
		{&pgconn.PgError{Code: "28000"}, true},
	} {
		if sqlState(test.err, "28000") != test.want {
			t.Fatal("login classification mismatch")
		}
	}
}

func TestNoRedirect(t *testing.T) {
	ctx = context.Background()
	var calls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	code, _ := request(origin.URL, "synthetic", nil)
	if code != 307 || calls.Load() != 0 {
		t.Fatal("redirect followed")
	}
}
