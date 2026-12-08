package gitlab

import (
	"slices"
	"testing"

	"github.com/dana-team/studio/internal/ports"
)

func TestThreeWay(t *testing.T) {
	base := ports.FileTree{"same": []byte("s"), "ours": []byte("o0"), "theirs": []byte("t0"), "both-same": []byte("b0"),
		"del-theirs": []byte("d"), "del-ours": []byte("d"), "conflict": []byte("c0\n"), "mod-del": []byte("m0"), "bin": []byte("x")}
	ours := ports.FileTree{"same": []byte("s"), "ours": []byte("o1"), "theirs": []byte("t0"), "both-same": []byte("b1"),
		"del-ours-gone": nil, "conflict": []byte("draft\n"), "mod-del": []byte("m1"), "bin": []byte("a\x00"), "new-ours": []byte("n")}
	delete(ours, "del-ours-gone")
	ours["del-theirs"] = []byte("d")
	theirs := ports.FileTree{"same": []byte("s"), "ours": []byte("o0"), "theirs": []byte("t1"), "both-same": []byte("b1"),
		"del-ours": []byte("d"), "conflict": []byte("main"), "bin": []byte("b\x00"), "new-theirs": []byte("n")}

	got, conflicts := threeWay(base, ours, theirs, "studio/draft", "main")
	want := map[string]string{
		"same": "s", "ours": "o1", "theirs": "t1", "both-same": "b1", "new-ours": "n", "new-theirs": "n",
		"conflict": "<<<<<<< studio/draft\ndraft\n=======\nmain\n>>>>>>> main\n",
		"mod-del":  "<<<<<<< studio/draft\nm1\n=======\n>>>>>>> main\n",
		"bin":      "a\x00",
	}
	for path, content := range want {
		if string(got[path]) != content {
			t.Errorf("%s = %q, want %q", path, got[path], content)
		}
	}
	for _, gone := range []string{"del-theirs", "del-ours"} {
		if _, ok := got[gone]; ok {
			t.Errorf("%s should be deleted", gone)
		}
	}
	slices.Sort(conflicts)
	if !slices.Equal(conflicts, []string{"bin", "conflict", "mod-del"}) {
		t.Fatalf("conflicts %v", conflicts)
	}
}
