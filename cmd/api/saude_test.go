package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConferirSaude(t *testing.T) {
	status := http.StatusOK
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer s.Close()
	if err := conferirSaude(context.Background(), s.URL); err != nil {
		t.Errorf("200 deveria passar: %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := conferirSaude(context.Background(), s.URL); err == nil {
		t.Error("503 deveria falhar")
	}
	s.Close()
	if err := conferirSaude(context.Background(), s.URL); err == nil {
		t.Error("sem servidor deveria falhar")
	}
}
