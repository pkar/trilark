package trilark_test

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/pkar/trilark"
)

func ExampleIndex_Search() {
	tmp, err := os.MkdirTemp("", "trilark-example")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	root := filepath.Join(tmp, "tree")
	if err := os.Mkdir(root, 0700); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "server.go"), []byte("package server\nfunc HandleRequest() {}\n"), 0600); err != nil {
		log.Fatal(err)
	}
	idx, err := trilark.Open(root, trilark.Options{CacheDir: filepath.Join(tmp, "cache")})
	if err != nil {
		log.Fatal(err)
	}
	defer idx.Close()
	ctx := context.Background()
	if _, err := idx.Refresh(ctx); err != nil {
		log.Fatal(err)
	}
	r, err := idx.Search(ctx, trilark.Query{Pattern: "HandleRequest", Include: []string{"*.go"}})
	if err != nil {
		log.Fatal(err)
	}
	if !r.Complete {
		log.Fatal("incomplete search")
	}
	for _, m := range r.Matches {
		fmt.Printf("%s:%d\n", m.Path, m.Line)
	}
	// Output: server.go:2
}
