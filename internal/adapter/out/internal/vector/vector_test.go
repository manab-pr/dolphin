package vector_test

import (
	"math"
	"slices"
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/out/internal/vector"
)

func TestEncodeRoundTrip(t *testing.T) {
	v := []float32{0, 1, -1.5, math.MaxFloat32, math.SmallestNonzeroFloat32}
	got, err := vector.Decode(vector.Encode(v))
	if err != nil || !slices.Equal(got, v) {
		t.Fatalf("round trip = %v, %v", got, err)
	}
	if _, err := vector.Decode([]byte{1, 2, 3}); err == nil {
		t.Error("decoded a truncated vector")
	}
}

func TestNormalizeAndDot(t *testing.T) {
	a, b := vector.Normalize([]float32{3, 4}), vector.Normalize([]float32{4, 3})
	if d := vector.Dot(a, a); math.Abs(d-1) > 1e-6 {
		t.Errorf("|a|² = %v", d)
	}
	if d := vector.Dot(a, b); math.Abs(d-0.96) > 1e-6 {
		t.Errorf("cos = %v, want 0.96", d)
	}
	if got := vector.Normalize([]float32{0, 0}); !slices.Equal(got, []float32{0, 0}) {
		t.Errorf("zero = %v", got)
	}
	if d := vector.Dot(a, []float32{1}); d != 0 {
		t.Errorf("mismatched lengths = %v", d)
	}
}

func TestKey(t *testing.T) {
	// The SHA-256 of "abc", which PostgreSQL's sha256() also gives, so a
	// migration can compute keys in SQL.
	if got := vector.Key("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Errorf("Key = %s", got)
	}
	if vector.Key("a") == vector.Key("b") {
		t.Error("different texts share a key")
	}
}
