// Command sign writes file.mldsa.sig, the ML-DSA-65 signature of file that
// release.Get checks, from the base64 seed in RELEASE_SIGNING_MLDSA_KEY. A
// seed whose public half is not release.Key fails: binaries would refuse the
// release.
package main

import (
	"crypto/mldsa"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/mainplane-ai/mainplane/pkg/release"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: sign <file>")
		os.Exit(2)
	}
	if err := sign(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

func sign(file string) error {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("RELEASE_SIGNING_MLDSA_KEY")))
	if err != nil {
		return errors.New("RELEASE_SIGNING_MLDSA_KEY is not base64")
	}
	sk, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed)
	if err != nil {
		return errors.New("RELEASE_SIGNING_MLDSA_KEY is not an ML-DSA seed")
	}
	if base64.StdEncoding.EncodeToString(sk.PublicKey().Bytes()) != release.Key {
		return errors.New("RELEASE_SIGNING_MLDSA_KEY is not the key in pkg/release/release.go")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	sig, err := sk.Sign(nil, b, nil)
	if err != nil {
		return err
	}
	return os.WriteFile(file+".mldsa.sig", sig, 0o644)
}
