package main

import (
	"reflect"
	"testing"
)

func TestNormalizeSpaceFlags(t *testing.T) {
	cases := []struct{ in, want []string }{
		{[]string{"note", "--space", "work"}, []string{"note", "-memory", "work"}},
		{[]string{"-space", "work", "x"}, []string{"-memory", "work", "x"}},
		{[]string{"--space=project/api"}, []string{"-memory=project/api"}},
		{[]string{"-space=ops"}, []string{"-memory=ops"}},
		{[]string{"-memory", "keep"}, []string{"-memory", "keep"}},
		{[]string{"text", "--", "--space", "literal"}, []string{"text", "--", "--space", "literal"}},
		{[]string{"spaceship", "--spacer"}, []string{"spaceship", "--spacer"}},
	}
	for _, c := range cases {
		if got := normalizeSpaceFlags(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("normalizeSpaceFlags(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
