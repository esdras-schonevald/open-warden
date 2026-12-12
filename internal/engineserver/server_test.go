package engineserver

import "testing"

func TestEnvWithOverrides(t *testing.T) {
	got := envWith([]string{"A=1", "B=2", "OPENCODE_CONFIG=/old"}, []string{"B=3", "OPENCODE_CONFIG=/new", "C=4"})
	want := map[string]string{"A": "1", "B": "3", "OPENCODE_CONFIG": "/new", "C": "4"}
	if len(got) != len(want) {
		t.Fatalf("unexpected env length: %v", got)
	}
	seen := map[string]int{}
	for _, kv := range got {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				key := kv[:i]
				seen[key]++
				if seen[key] > 1 {
					t.Fatalf("duplicate key %q in %v", key, got)
				}
				if want[key] != kv[i+1:] {
					t.Fatalf("key %q = %q, want %q", key, kv[i+1:], want[key])
				}
				break
			}
		}
	}
}
