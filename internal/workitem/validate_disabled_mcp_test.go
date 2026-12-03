package workitem

import (
	"reflect"
	"strings"
	"testing"
)

func TestValidateDisabledMCPServers(t *testing.T) {
	got, err := ValidateDisabledMCPServers([]string{" aseprite ", "", "PixelLab", "ASEPRITE", "pixellab"})
	if err != nil || !reflect.DeepEqual(got, []string{"aseprite", "PixelLab"}) {
		t.Fatalf("got %v err %v", got, err)
	}
	many := make([]string, MaxDisabledMCPServers+1)
	for i := range many {
		many[i] = strings.Repeat("x", 3) + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	if _, err := ValidateDisabledMCPServers(many); err == nil {
		t.Fatal("expected too-many error")
	}
	if _, err := ValidateDisabledMCPServers([]string{strings.Repeat("a", 201)}); err == nil {
		t.Fatal("expected too-long error")
	}
	if got, err := ValidateDisabledMCPServers(nil); err != nil || len(got) != 0 {
		t.Fatalf("nil: %v %v", got, err)
	}
}
