package main

import "testing"

func TestVersionDefined(t *testing.T) {
	if version == "" {
		t.Fatal("version must not be empty")
	}
}
