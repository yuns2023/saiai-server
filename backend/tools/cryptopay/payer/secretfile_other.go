//go:build !unix

package payer

import (
	"errors"
	"os"
)

func openNoFollow(string) (*os.File, error) {
	return nil, errors.New("payer: secret files are supported on unix only")
}

func checkSecretFile(*os.File) error {
	return errors.New("payer: secret files are supported on unix only")
}
