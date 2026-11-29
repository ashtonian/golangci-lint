package goimports

import (
	"strings"

	"golang.org/x/tools/imports"

	"github.com/golangci/golangci-lint/v2/pkg/config"
)

const Name = "goimports"

type Formatter struct {
	session *imports.Session
}

func New(settings *config.GoImportsSettings) *Formatter {
	if settings != nil {
		imports.LocalPrefix = strings.Join(settings.LocalPrefixes, ",")
	}

	session := imports.NewSession(imports.LocalPrefix)
	formatter := &Formatter{session: session}
	return formatter
}

func (*Formatter) Name() string {
	return Name
}

func (f *Formatter) Format(filename string, src []byte) ([]byte, error) {
	if f == nil || f.session == nil {
		formatted, err := imports.Process(filename, src, nil)
		return formatted, err
	}
	formatted, err := f.session.Process(filename, src, nil)
	return formatted, err
}
