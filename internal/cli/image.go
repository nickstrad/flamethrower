package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/nickstrad/flamethrower/internal/httpapi"
)

// imageJSON is images/out/<arch>/image.json from images/build-images.sh.
type imageJSON struct {
	Arch         string `json:"arch"`
	Kernel       string `json:"kernel"`
	Rootfs       string `json:"rootfs"`
	BootArgs     string `json:"boot_args"`
	InitContract int    `json:"init_contract"`
}

func readImageDir(dir string) (imageJSON, error) {
	var m imageJSON
	b, err := os.ReadFile(filepath.Join(dir, "image.json"))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

func imageCmd(env *Env) *cobra.Command {
	c := &cobra.Command{Use: "image", Short: "Push and show images"}
	var expect string
	push := &cobra.Command{Use: "push NAME:TAG DIR...", Short: "Upload kernels and rootfs images (one DIR per architecture) and publish the tag",
		Long: `Each DIR is an images/out/<arch> directory (image.json, kernel, rootfs). The blobs are
uploaded through signed URLs, then the tag is published create-if-absent, or moved with
--expect <current manifest digest>. Output (--json): {digest, manifest}.`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, tag, ok := cut(args[0])
			if !ok {
				return UsageError{fmt.Errorf("want NAME:TAG")}
			}
			cl := env.client()
			req := httpapi.PutTagRequest{Expect: expect, InitContract: 1, Archs: map[string]httpapi.ArchImageDTO{}}
			for _, dir := range args[1:] {
				m, err := readImageDir(dir)
				if err != nil {
					return err
				}
				goarch := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[m.Arch]
				if goarch == "" {
					return fmt.Errorf("%s: unknown arch %q", dir, m.Arch)
				}
				kd, _, err := uploadBlob(cmd.Context(), cl, filepath.Join(dir, m.Kernel))
				if err != nil {
					return err
				}
				rd, _, err := uploadBlob(cmd.Context(), cl, filepath.Join(dir, m.Rootfs))
				if err != nil {
					return err
				}
				req.Archs[goarch] = httpapi.ArchImageDTO{Kernel: kd.String(), Rootfs: rd.String(), BootArgs: m.BootArgs}
			}
			out, err := cl.PutTag(cmd.Context(), name, tag, req)
			if err != nil {
				return err
			}
			if env.JSON {
				return env.printJSON(out)
			}
			fmt.Fprintf(env.Out, "%s:%s %s\n", name, tag, out.Digest)
			return nil
		}}
	push.Flags().StringVar(&expect, "expect", "", "move the tag only if its manifest digest is this")
	c.AddCommand(push, &cobra.Command{Use: "get NAME:TAG", Short: "Show a tag's manifest", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, tag, ok := cut(args[0])
			if !ok {
				return UsageError{fmt.Errorf("want NAME:TAG")}
			}
			out, err := env.client().GetTag(cmd.Context(), name, tag)
			if err != nil {
				return err
			}
			return env.printJSON(out)
		}})
	return c
}

func cut(s string) (string, string, bool) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ':' {
			return s[:i], s[i+1:], i > 0 && i < len(s)-1
		}
	}
	return "", "", false
}
