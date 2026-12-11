package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToolsAddChecksNames(t *testing.T) {
	tl := tools{dir: t.TempDir()}
	for _, bad := range []string{"-oops", "a b", "x;rm", ""} {
		if err := tl.add([]string{bad}); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	if err := tl.add(nil); err != nil {
		t.Fatal(err)
	}
}

// What a package's install scripts would do as root, done in the tools folder.
func TestToolsFixUp(t *testing.T) {
	tl := tools{dir: t.TempDir()}
	r, ma := tl.root(), multiarch()
	write := func(p, s string, mode os.FileMode) {
		os.MkdirAll(filepath.Dir(filepath.Join(r, p)), 0o755)
		os.WriteFile(filepath.Join(r, p), []byte(s), mode)
	}
	write("usr/bin/gcc", "", 0o755)
	write("usr/bin/g++", "", 0o755)
	write("usr/bin/git", "", 0o755)
	write("usr/lib/"+ma+"/libc_nonshared.a", "", 0o644)
	write("usr/lib/"+ma+"/libc.so", "/* GNU ld script */\nGROUP ( /lib/"+ma+"/libc.so.6 /usr/lib/"+ma+"/libc_nonshared.a )\n", 0o644)
	write("etc/java-17/security/java.security", "", 0o644)
	jdk := "usr/lib/jvm/java-17-openjdk-amd64"
	write(jdk+"/bin/java", "", 0o755)
	write(jdk+"/bin/javac", "", 0o755)
	os.MkdirAll(filepath.Join(r, jdk, "conf"), 0o755)
	os.Symlink("/etc/java-17/security/java.security", filepath.Join(r, jdk, "conf", "java.security"))
	os.Symlink("/bin/sh", filepath.Join(r, "usr", "bin", "sh-link")) // on the server: left alone

	tl.fixUp()

	if l, _ := os.Readlink(filepath.Join(r, "usr/bin/cc")); l != "gcc" {
		t.Errorf("cc -> %q", l)
	}
	if l, _ := os.Readlink(filepath.Join(r, "usr/bin/c++")); l != "g++" {
		t.Errorf("c++ -> %q", l)
	}
	if l, _ := os.Readlink(filepath.Join(r, "usr/bin/javac")); l != filepath.Join(r, jdk, "bin", "javac") {
		t.Errorf("javac -> %q", l)
	}
	b, _ := os.ReadFile(filepath.Join(r, "usr/lib/"+ma+"/libc.so"))
	if !strings.Contains(string(b), " /lib/"+ma+"/libc.so.6 "+r+"/usr/lib/"+ma+"/libc_nonshared.a ") {
		t.Errorf("libc.so: %s", b)
	}
	if l, _ := os.Readlink(filepath.Join(r, jdk, "conf", "java.security")); l != filepath.Join(r, "etc/java-17/security/java.security") {
		t.Errorf("java.security -> %q", l)
	}
	if l, _ := os.Readlink(filepath.Join(r, "usr/bin/sh-link")); l != "/bin/sh" {
		t.Errorf("a link to the server's own file changed: %q", l)
	}
	w, _ := os.ReadFile(filepath.Join(tl.dir, "wrap", "cc"))
	if !strings.Contains(string(w), "exec "+filepath.Join(r, "usr/bin/cc")+` "$@" -idirafter `+filepath.Join(r, "usr/include", ma)) {
		t.Errorf("cc wrapper: %s", w)
	}
	g, _ := os.ReadFile(filepath.Join(tl.dir, "wrap", "git"))
	if !strings.Contains(string(g), "GIT_EXEC_PATH="+filepath.Join(r, "usr/lib/git-core")+" ") || !strings.Contains(string(g), "exec "+filepath.Join(r, "usr/bin/git")+` "$@"`) {
		t.Errorf("git wrapper: %s", g)
	}
	env := strings.Join(tl.env("/usr/bin:/bin"), "\n")
	for _, want := range []string{"PATH=" + filepath.Join(tl.dir, "wrap") + ":", "JAVA_HOME=" + filepath.Join(r, jdk), filepath.Join(r, jdk, "lib"), "NOOK_TOOLS=" + r} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %q:\n%s", want, env)
		}
	}
	if strings.Contains(env, "CPATH=") {
		t.Error("CPATH breaks C++'s #include_next")
	}
}
