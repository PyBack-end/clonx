package main

import (
	"reflect"
	"testing"
)

func TestNormalizeURL(t *testing.T) {
	got, parsed, err := normalizeURL("example.com/path")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://example.com/path" {
		t.Fatalf("unexpected URL: %s", got)
	}
	if parsed.Hostname() != "example.com" {
		t.Fatalf("unexpected host: %s", parsed.Hostname())
	}
}

func TestNormalizeURLRejectsUnsupportedSchemes(t *testing.T) {
	for _, input := range []string{"ftp://example.com", "https:///missing-host", "not a URL"} {
		if _, _, err := normalizeURL(input); err == nil {
			t.Errorf("expected %q to fail", input)
		}
	}
}

func TestReorderFlagsAllowsOptionsAfterURL(t *testing.T) {
	input := []string{"https://example.com", "--render", "--pages", "12", "--serve", "127.0.0.1:8080"}
	want := []string{"--render", "--pages", "12", "--serve", "127.0.0.1:8080", "https://example.com"}
	if got := reorderFlags(input); !reflect.DeepEqual(got, want) {
		t.Fatalf("reorderFlags() = %#v, want %#v", got, want)
	}
}

func TestReorderFlagsKeepsBooleanFlagWithoutValue(t *testing.T) {
	input := []string{"https://example.com", "--render"}
	want := []string{"--render", "https://example.com"}
	if got := reorderFlags(input); !reflect.DeepEqual(got, want) {
		t.Fatalf("reorderFlags() = %#v, want %#v", got, want)
	}
}

func TestRunHelpAndVersionFlags(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"--version"}, {"-v"}} {
		if err := run(args); err != nil {
			t.Errorf("run(%q) = %v", args, err)
		}
	}
}
