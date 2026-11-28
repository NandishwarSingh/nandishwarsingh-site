package main

import (
	"strings"
	"testing"
)

func TestMarkdown(t *testing.T) {
	src := "## Run it: `ls -l`\n\nList with `ls *.txt | wc -l` and **care**, see [man](https://man7.org/) [bad](javascript:alert(1)).\n\n" +
		"```\n$ echo \"a<b\" > out.txt\n$ cat out.txt \\\n    | wc -c\n4\n```\n\n" +
		"| Bit | Means |\n|---|---|\n| `r` | read, see `ls | head` |\n\n" +
		"::: Answer\nRun:\n\n```\n$ pwd\n:::\n```\n:::\n\n" +
		"- one\n  still one\n- two\n\n```\nubuntu@linux:~$ sudo -i\nroot@linux:/etc# id -u\n0\nuser@ is not a prompt\n```\n\n" +
		"```\n$ cat > f << EOF\n> one\n> EOF\n$ cat f\none\n> quoted output\n```\n\n## Run it: ls -l\n"
	body, contents := markdown(src)
	got := string(body)
	for _, want := range []string{
		`<h2 id="run-it-ls-l">Run it: <code>ls -l</code></h2>`,
		`<code>ls *.txt | wc -l</code> and <b>care</b>`,
		`<a href="https://man7.org/">man</a> bad).`,
		"<pre><span>$ </span><b>echo \"a&lt;b\" &gt; out.txt</b>\n<span>$ </span><b>cat out.txt \\</b>\n<b>    | wc -c</b>\n4</pre>",
		"<tr><th>Bit</th><th>Means</th></tr><tr><td><code>r</code></td><td>read, see <code>ls | head</code></td></tr>",
		"<details><summary>Answer</summary><p>Run:</p><pre><span>$ </span><b>pwd</b>\n:::</pre></details>",
		"<ul><li>one still one</li><li>two</li></ul>",
		"<span>ubuntu@linux:~$ </span><b>sudo -i</b>\n<span>root@linux:/etc# </span><b>id -u</b>\n0\nuser@ is not a prompt",
		"<span>$ </span><b>cat &gt; f &lt;&lt; EOF</b>\n<span>&gt; </span><b>one</b>\n<span>&gt; </span><b>EOF</b>\n<span>$ </span><b>cat f</b>\none\n&gt; quoted output",
		`<h2 id="run-it-ls-l-2">`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("markdown lacks %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "javascript:") {
		t.Error("a javascript: link survived")
	}
	if len(contents) != 2 || contents[0].Title != "Run it: ls -l" || contents[0].Href != "#run-it-ls-l" {
		t.Errorf("contents: %+v", contents)
	}
}

func TestMinifyKeepsPre(t *testing.T) {
	got := string(minify([]byte("<main>\n<p>a\nb</p>\n<pre>$ ls\n  x</pre>\n<p>c</p>\n</main>")))
	if want := "<main><p>a b</p><pre>$ ls\n  x</pre><p>c</p></main>"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestBudget(t *testing.T) {
	for path, want := range map[string]int{"/": homeMaxBytes, "/contact/": maxPageBytes, "/linux/": courseMaxBytes, "/linux/ssh/": courseMaxBytes} {
		if got := budget(path); got != want {
			t.Errorf("budget(%q) = %d, want %d", path, got, want)
		}
	}
}
