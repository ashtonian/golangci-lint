// A command's error messages start with its name, the last element of its import path less
// a major version suffix, not with "main".
package main

import (
	"errors"
	"fmt"
)

var errStep = errors.New("step")

func step() error { return errStep }

func archive(register func(func() error)) error {
	err := step()
	register(func() error {
		return fmt.Errorf("archiver: write zip: %w", err) // want "return of a call result"
	})
	return err
}

func main() {}
