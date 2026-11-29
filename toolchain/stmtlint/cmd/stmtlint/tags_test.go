package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSetsTags(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{name: "no flags", args: []string{"./..."}},
		{name: "joined value", args: []string{"-tags=unit", "./..."}, want: true},
		{name: "separate value", args: []string{"-tags", "unit", "./..."}, want: true},
		{name: "double dash", args: []string{"--tags=unit", "./..."}, want: true},
		{name: "after another flag", args: []string{"-c", "3", "-tags=unit", "./..."}, want: true},
		{name: "other flags only", args: []string{"-fix", "-json", "./..."}},
		{name: "a flag that only starts with tags", args: []string{"-tagsfile=x", "./..."}},
		{name: "after the terminator", args: []string{"--", "-tags=unit"}},
		{name: "a package named tags", args: []string{"tags"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := setsTags(tt.args)
			assert.Equal(t, tt.want, got)
		})
	}
}
