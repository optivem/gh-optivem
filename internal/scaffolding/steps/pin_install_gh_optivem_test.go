package steps

import "testing"

func TestPinInstallGhOptivemText(t *testing.T) {
	in := "    steps:\n" +
		"      - name: Install gh-optivem CLI extension\n" +
		"        uses: optivem/actions/install-gh-optivem@v1\n" +
		"        with:\n" +
		"          github-token: ${{ secrets.GITHUB_TOKEN }}\n" +
		"      - name: Other\n" +
		"        uses: optivem/actions/install-gh-optivem@v1\r\n" +
		"        with:\r\n" +
		"          github-token: x\r\n"
	want := "    steps:\n" +
		"      - name: Install gh-optivem CLI extension\n" +
		"        uses: optivem/actions/install-gh-optivem@v1\n" +
		"        with:\n" +
		"          ref: abc123\n" +
		"          github-token: ${{ secrets.GITHUB_TOKEN }}\n" +
		"      - name: Other\n" +
		"        uses: optivem/actions/install-gh-optivem@v1\r\n" +
		"        with:\r\n" +
		"          ref: abc123\r\n" +
		"          github-token: x\r\n"
	got, n := pinInstallGhOptivemText(in, "abc123")
	if n != 2 {
		t.Fatalf("pinned %d steps, want 2", n)
	}
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestPinInstallGhOptivemTextSkipsStepWithoutWith(t *testing.T) {
	in := "      - uses: optivem/actions/install-gh-optivem@v1\n      - run: echo\n"
	if _, n := pinInstallGhOptivemText(in, "abc123"); n != 0 {
		t.Errorf("pinned %d steps, want 0 (the caller fails on the mismatch)", n)
	}
}
