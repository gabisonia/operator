package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"operator/config"
)

func TestLocalEmbeddingsMAFAdapter(t *testing.T) {
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "test-cloud-only")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string
			Model string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path != "/v1/embeddings" || req.Model != "nomic-embed-text" || r.Header.Get("Authorization") != "Bearer ollama" {
			t.Error(r.URL.Path, req.Model)
		}
		w.Header().Set("Content-Type", "application/json")
		switch len(req.Input) {
		case 2:
			if req.Input[0] != "search_document: one" || req.Input[1] != "search_document: two" {
				t.Error(req.Input)
			}
			// MAF maps provider indexes back into input order.
			fmt.Fprint(w, `{"data":[{"index":1,"embedding":[0,1]},{"index":0,"embedding":[1,0]}]}`)
		case 1:
			if req.Input[0] != "search_query: test" {
				t.Error(req.Input)
			}
			fmt.Fprint(w, `{"data":[{"index":0,"embedding":[0.5,1]}]}`)
		default:
			t.Error(req.Input)
		}
	}))
	defer server.Close()
	cfg.Local.Endpoint = server.URL
	client := NewLocalEmbeddings(cfg)
	docs, err := client.Embed(t.Context(), []string{"one", "two"}, false)
	if err != nil || len(docs) != 2 || docs[0][0] != 1 || docs[1][1] != 1 {
		t.Fatal(docs, err)
	}
	query, err := client.Embed(t.Context(), []string{"test"}, true)
	if err != nil || len(query) != 1 || query[0][0] != 0.5 {
		t.Fatal(query, err)
	}
}
