// Storetool operates only the explicitly configured owned campaign prefix.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"io"
	"os"
	"time"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	s, err := objstore.NewS3(ctx, objstore.S3Config{Endpoint: os.Getenv("FLAME_S3_ENDPOINT"), Bucket: os.Getenv("FLAME_S3_BUCKET"), Prefix: os.Getenv("FLAME_S3_PREFIX"), AccessKey: os.Getenv("FLAME_S3_ACCESS_KEY"), SecretKey: os.Getenv("FLAME_S3_SECRET_KEY")})
	must(err)
	must(s.EnsureBucket(ctx))
	args := os.Args[1:]
	switch args[0] {
	case "put", "create":
		b, e := io.ReadAll(os.Stdin)
		must(e)
		if args[0] == "put" {
			must(s.Put(ctx, args[1], b))
		} else {
			must(s.CreateIfAbsent(ctx, args[1], b))
		}
	case "get":
		b, _, e := s.Get(ctx, args[1], 128<<20)
		must(e)
		os.Stdout.Write(b)
	case "list":
		var out []objstore.Info
		after := ""
		for {
			a, n, e := s.List(ctx, args[1], after, 1000)
			must(e)
			out = append(out, a...)
			if n == "" {
				break
			}
			after = n
		}
		must(json.NewEncoder(os.Stdout).Encode(out))
	case "delete":
		must(s.Delete(ctx, args[1]))
	default:
		panic("unknown op")
	}
}
func must(e error) {
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
