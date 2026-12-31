package main

import (
	"slices"
	"testing"
)

func TestMergePeers(t *testing.T) {
	kitchen := peer{Name: "Kitchen", IP: "192.0.2.1", Port: 8181}
	office := peer{Name: "Office", IP: "192.0.2.2", Port: 8181}
	moved := peer{Name: "Office", IP: "192.0.2.9", Port: 8181}
	den := peer{Name: "Den", IP: "192.0.2.2", Port: 8181}
	missed := map[string]int{}
	var listed []peer
	for i, step := range []struct{ found, want []peer }{
		{[]peer{kitchen, office}, []peer{kitchen, office}},
		{[]peer{kitchen}, []peer{kitchen, office}},         // missed once
		{[]peer{kitchen, office}, []peer{kitchen, office}}, // back, so the count starts again
		{[]peer{office}, []peer{kitchen, office}},
		{[]peer{office}, []peer{office}}, // missed twice
		{[]peer{moved}, []peer{moved}},   // new address
		{[]peer{office}, []peer{office}},
		{[]peer{den}, []peer{den}}, // renamed, so the old name goes at once
		{nil, []peer{den}},
		{nil, nil},
	} {
		listed = mergePeers(listed, step.found, missed)
		if !slices.Equal(listed, step.want) {
			t.Fatalf("step %d: %v, want %v", i, listed, step.want)
		}
	}
	if len(missed) != 0 {
		t.Errorf("left-over counts: %v", missed)
	}
}
