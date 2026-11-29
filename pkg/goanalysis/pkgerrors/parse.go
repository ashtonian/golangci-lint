package pkgerrors

import (
	"errors"
	"fmt"
	"go/token"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/golangci/golangci-lint/v2/pkg/result"
)

func parseError(srcErr packages.Error) (*result.Issue, error) {
	pos, err := parseErrorPosition(srcErr.Pos)
	if err != nil {
		return nil, err
	}

	issue := &result.Issue{
		Pos:        *pos,
		Text:       srcErr.Msg,
		FromLinter: "typecheck",
	}
	return issue, nil
}

func parseErrorPosition(pos string) (*token.Position, error) {
	// Parse from the right because the filename may include a drive letter or other colons.
	last := strings.LastIndexByte(pos, ':')
	if last < 0 {
		err := errors.New("missing position separator")
		return nil, err
	}

	file := pos[:last]
	suffix := pos[last+1:]
	line, err := strconv.Atoi(suffix)
	if err != nil {
		err = fmt.Errorf("parsing position %q: %w", pos, err)
		return nil, err
	}

	var column int
	previous := strings.LastIndexByte(file, ':')
	if previous >= 0 {
		previousLine, lineErr := strconv.Atoi(file[previous+1:])
		if lineErr == nil {
			file = file[:previous]
			column = line
			line = previousLine
		}
	}

	position := &token.Position{
		Filename: file,
		Line:     line,
		Column:   column,
	}
	return position, nil
}
