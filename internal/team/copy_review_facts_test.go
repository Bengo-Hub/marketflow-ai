package team

import "testing"

func TestFiguresInFacts(t *testing.T) {
	facts := "THIS AD'S OFFERING:\nOffering: Tech Explorers (Ages 6-10)\nPrice: KES 8,000\nDescription: 8 weeks. In-person (Kisumu)."
	if !figuresInFacts(`"8 weeks, KES 8,000"`, facts) {
		t.Fatal("the catalogue's own price and length must pass")
	}
	if figuresInFacts("8 weeks, KES 6,000", facts) {
		t.Fatal("a price not in the facts must not pass")
	}
	if figuresInFacts("The best coding class", facts) {
		t.Fatal("a claim with no figure is never let through this way")
	}
	if !figuresInFacts("KES 8000", facts) {
		t.Fatal("8000 and 8,000 are the same figure")
	}
}
