package main

// Build tools without root: Debian packages a job needs (a C compiler, unzip, a JDK) are downloaded with apt and
// unpacked into the app's own tools folder, which every job gets on its PATH. Nothing is installed on the server
// and jobs stay in nook's sandbox. apt works out what each package needs against what the server already has.
//
// Two ways in: the TOOLS setting (installed when the app starts, so changing it applies at once), and
// `nook-tools add PKG...` from a job, for one workflow's own needs. Both add to the same shared folder.
//
// Unpacked like this, a package doesn't run its install scripts, so what those would do as root is done here
// instead where it matters (cc and c++, a JDK's java). A package that has to run as a system service won't work.

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

var debNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{0,99}$`)

// tools is the shared folder: root is what's unpacked (root/usr/bin...), apt is apt's own lists and cache.
type tools struct {
	dir    string
	status string // the server's installed packages, for apt; /var/lib/dpkg/status unless a test says otherwise
}

func (t tools) root() string { return filepath.Join(t.dir, "root") }
func (t tools) apt() string  { return filepath.Join(t.dir, "apt") }

func multiarch() string {
	return map[string]string{"amd64": "x86_64-linux-gnu", "arm64": "aarch64-linux-gnu"}[runtime.GOARCH]
}

// aptArgs points apt at the app's own lists and cache, and at the server's installed packages, so it downloads
// only what the server doesn't already have. No root and no lock on the server's apt.
func (t tools) aptArgs() []string {
	a := t.apt()
	return []string{
		"-o", "Dir::State=" + filepath.Join(a, "state"),
		"-o", "Dir::State::status=" + cmp.Or(t.status, "/var/lib/dpkg/status"),
		"-o", "Dir::Cache=" + filepath.Join(a, "cache"),
		"-o", "Debug::NoLocking=1",
		"-q",
	}
}

// lock holds the tools folder for one add at a time: jobs on several slots may add at once.
func (t tools) lock() (func(), error) {
	os.MkdirAll(t.dir, 0o755)
	f, err := os.OpenFile(filepath.Join(t.dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func run(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return string(out), err
}

func lastLinesOf(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, "\n")
}

// add downloads and unpacks pkgs and what they need into the tools folder. Packages already unpacked are kept.
func (t tools) add(pkgs []string) error {
	for _, p := range pkgs {
		if !debNameRE.MatchString(p) {
			return fmt.Errorf("%q isn't a package name", p)
		}
	}
	if len(pkgs) == 0 {
		return nil
	}
	unlock, err := t.lock()
	if err != nil {
		return err
	}
	defer unlock()
	for _, d := range []string{"state/lists/partial", "cache/archives/partial"} {
		os.MkdirAll(filepath.Join(t.apt(), d), 0o755)
	}
	os.MkdirAll(t.root(), 0o755)
	args := t.aptArgs()
	// the lists, when there are none yet or a package isn't in them (a fresh name, or old lists)
	lists, _ := filepath.Glob(filepath.Join(t.apt(), "state", "lists", "*Packages*"))
	if len(lists) == 0 {
		if err := t.update(args); err != nil {
			return err
		}
	}
	download := func() (string, error) {
		return run("apt-get", append(append(args, "install", "--download-only", "--no-install-recommends", "-y"), pkgs...)...)
	}
	out, err := download()
	if err != nil {
		if uerr := t.update(args); uerr != nil {
			return uerr
		}
		if out, err = download(); err != nil {
			return fmt.Errorf("apt couldn't get %s:\n%s", strings.Join(pkgs, " "), lastLinesOf(out, 6))
		}
	}
	debs, _ := filepath.Glob(filepath.Join(t.apt(), "cache", "archives", "*.deb"))
	sort.Strings(debs)
	done := t.unpacked()
	var added []string
	for _, d := range debs {
		name := filepath.Base(d)
		if done[name] {
			continue
		}
		if out, err := run("dpkg-deb", "-x", d, t.root()); err != nil {
			return fmt.Errorf("unpacking %s: %v\n%s", name, err, lastLinesOf(out, 4))
		}
		added = append(added, name)
		done[name] = true
	}
	if len(added) > 0 {
		f, err := os.OpenFile(filepath.Join(t.dir, "unpacked"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			f.WriteString(strings.Join(added, "\n") + "\n")
			f.Close()
		}
		log.Printf("tools: unpacked %d packages for %s", len(added), strings.Join(pkgs, " "))
	}
	t.fixUp()
	return nil
}

func (t tools) update(args []string) error {
	if out, err := run("apt-get", append(args, "update")...); err != nil {
		return fmt.Errorf("apt-get update: %v\n%s", err, lastLinesOf(out, 6))
	}
	return nil
}

func (t tools) unpacked() map[string]bool {
	m := map[string]bool{}
	b, _ := os.ReadFile(filepath.Join(t.dir, "unpacked"))
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" {
			m[l] = true
		}
	}
	return m
}

// fixUp does what packages' install scripts would have as root, where builds notice: the cc and c++ links
// (update-alternatives), and links for a JDK's programs (java, javac) in usr/bin.
func (t tools) fixUp() {
	bin := filepath.Join(t.root(), "usr", "bin")
	os.MkdirAll(bin, 0o755) // a JDK alone brings no usr/bin
	link := func(name, target string) {
		p := filepath.Join(bin, name)
		if _, err := os.Lstat(p); err == nil {
			return
		}
		if _, err := os.Stat(filepath.Join(bin, target)); err == nil {
			os.Symlink(target, p)
		}
	}
	link("cc", "gcc")
	link("c++", "g++")
	link("cpp", filepath.Base(newest(filepath.Join(bin, "cpp-*"))))
	t.fixAbsoluteLinks() // first: keytool needs the JDK's own config, which is links into /etc
	t.javaCerts()
	t.fixAbsoluteLinks() // and again, for the JDK's link to the trust store just made
	t.fixLinkerScripts()
	t.wrap()
	if jdk := t.javaHome(); jdk != "" {
		entries, _ := os.ReadDir(filepath.Join(jdk, "bin"))
		for _, e := range entries {
			p := filepath.Join(bin, e.Name())
			if _, err := os.Lstat(p); err != nil {
				os.Symlink(filepath.Join(jdk, "bin", e.Name()), p)
			}
		}
	}
}

// javaCerts makes the JDK's trust store, which ca-certificates-java's install script would build as root: without
// it a JDK can't open an HTTPS connection (Gradle downloading anything). From the server's own CA certificates.
func (t tools) javaCerts() {
	j := t.javaHome()
	store := filepath.Join(t.root(), "etc", "ssl", "certs", "java", "cacerts")
	if j == "" || exists(store) || exists("/etc/ssl/certs/java/cacerts") {
		return
	}
	if !exists("/etc/ssl/certs/ca-certificates.crt") {
		log.Print("tools: no CA certificates on the server for Java (/etc/ssl/certs/ca-certificates.crt)")
		return
	}
	work, err := os.MkdirTemp(t.dir, "certs-")
	if err != nil {
		return
	}
	defer os.RemoveAll(work)
	os.MkdirAll(filepath.Dir(store), 0o755)
	tmp := store + ".new"
	os.Remove(tmp)
	// one JVM for all of them (Java runs a single source file directly), where keytool takes one per certificate
	src := filepath.Join(work, "TrustStore.java")
	os.WriteFile(src, []byte(trustStoreJava), 0o644)
	cmd := exec.Command(filepath.Join(j, "bin", "java"), src, "/etc/ssl/certs/ca-certificates.crt", tmp)
	cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH="+filepath.Join(j, "lib"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		log.Printf("tools: Java trust store: %v %s", err, lastLinesOf(string(out), 3))
		return
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	if os.Rename(tmp, store) == nil {
		log.Printf("tools: Java trust store with %d CA certificates", n)
	}
}

// trustStoreJava writes every certificate in a PEM bundle into a JKS trust store (readable without a password,
// like Debian's own), and prints how many.
const trustStoreJava = `import java.io.*; import java.security.KeyStore; import java.security.cert.*;
class TrustStore { public static void main(String[] a) throws Exception {
  KeyStore ks = KeyStore.getInstance("JKS"); ks.load(null, null);
  int n = 0;
  try (InputStream in = new BufferedInputStream(new FileInputStream(a[0]))) {
    for (Certificate c : CertificateFactory.getInstance("X.509").generateCertificates(in)) ks.setCertificateEntry("ca-" + n++, c);
  }
  try (OutputStream out = new FileOutputStream(a[1])) { ks.store(out, "changeit".toCharArray()); }
  System.out.println(n); } }
`

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// fixAbsoluteLinks points links that name an absolute path (a JDK's conf files are links into /etc/java-17-...)
// at the copy in the tools folder, where the package put it there and the server has none.
func (t tools) fixAbsoluteLinks() {
	r := t.root()
	filepath.WalkDir(r, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.Type()&os.ModeSymlink == 0 {
			return nil
		}
		target, err := os.Readlink(p)
		if err != nil || !filepath.IsAbs(target) || strings.HasPrefix(target, r) {
			return nil
		}
		if _, err := os.Lstat(filepath.Join(r, target)); err != nil {
			return nil
		}
		if _, err := os.Stat(target); err == nil {
			return nil // the server has it too: leave the package's own link
		}
		os.Remove(p)
		os.Symlink(filepath.Join(r, target), p)
		return nil
	})
}

// fixLinkerScripts points the linker scripts that stand in for some libraries (libc.so is "GROUP ( /lib/...
// libc.so.6 /usr/lib/.../libc_nonshared.a ... )") at their files in the tools folder, where those are unpacked
// here rather than on the server.
func (t tools) fixLinkerScripts() {
	r := t.root()
	for _, dir := range []string{filepath.Join("usr", "lib", multiarch()), filepath.Join("lib", multiarch()), filepath.Join("usr", "lib")} {
		entries, _ := os.ReadDir(filepath.Join(r, dir))
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".so") || !e.Type().IsRegular() {
				continue
			}
			p := filepath.Join(r, dir, e.Name())
			b, err := os.ReadFile(p)
			if err != nil || len(b) > 4096 || !strings.Contains(string(b), "GROUP") {
				continue
			}
			fixed := linkerPathRE.ReplaceAllStringFunc(string(b), func(path string) string {
				if strings.HasPrefix(path, r) {
					return path
				}
				if _, err := os.Stat(filepath.Join(r, path)); err == nil {
					return filepath.Join(r, path)
				}
				return path
			})
			if fixed != string(b) {
				os.WriteFile(p, []byte(fixed), 0o644)
			}
		}
	}
}

var linkerPathRE = regexp.MustCompile(`/[A-Za-z0-9_./+-]+`)

func newest(glob string) string {
	m, _ := filepath.Glob(glob)
	if len(m) == 0 {
		return "missing"
	}
	sort.Strings(m)
	return m[len(m)-1]
}

// javaHome is the newest JDK unpacked here, if any.
func (t tools) javaHome() string {
	m, _ := filepath.Glob(filepath.Join(t.root(), "usr", "lib", "jvm", "java-*"))
	m = slices.DeleteFunc(m, func(p string) bool {
		_, err := os.Stat(filepath.Join(p, "bin", "java"))
		return err != nil
	})
	if len(m) == 0 {
		return ""
	}
	sort.Strings(m)
	return m[len(m)-1]
}

// env is what a job needs to use the tools: PATH first, then where the linker and the dynamic loader look. The
// folders are on it whether or not anything is unpacked yet, so a package a job adds is found straight away.
// Headers aren't here: CPATH would put them ahead of the compiler's own, which breaks C++'s #include_next, so the
// compiler wrappers (wrap) add them after the system's instead.
func (t tools) env(path string) []string {
	r, ma := t.root(), multiarch()
	join := func(ps ...string) string {
		for i, p := range ps {
			ps[i] = filepath.Join(r, p)
		}
		return strings.Join(ps, ":")
	}
	libs := join("usr/lib/"+ma, "lib/"+ma, "usr/lib")
	ld := libs
	j := t.javaHome()
	if j != "" { // Debian's JDK finds libjli and friends through the system's loader config, not its own path
		ld += ":" + filepath.Join(j, "lib")
	}
	out := []string{
		"PATH=" + filepath.Join(t.dir, "wrap") + ":" + join("usr/local/bin", "usr/bin", "bin") + ":" + filepath.Join(t.dir, "bin") + ":" + path,
		"LIBRARY_PATH=" + libs,
		"LD_LIBRARY_PATH=" + ld,
		"PKG_CONFIG_PATH=" + join("usr/lib/"+ma+"/pkgconfig", "usr/share/pkgconfig", "usr/lib/pkgconfig"),
		"NOOK_TOOLS=" + r,
	}
	if j != "" {
		out = append(out, "JAVA_HOME="+j)
	}
	return out
}

// wrap puts small scripts in front of git and the C and C++ compilers that add the tools folder's headers after the
// system's (-idirafter), so #include <stdlib.h> finds libc6-dev's headers here and C++'s #include_next still works.
func (t tools) wrap() {
	dir := filepath.Join(t.dir, "wrap")
	os.MkdirAll(dir, 0o755)
	r, ma := t.root(), multiarch()
	for _, name := range []string{"cc", "gcc", "c++", "g++", "cpp", ma + "-gcc", ma + "-g++"} {
		real := filepath.Join(r, "usr", "bin", name)
		p := filepath.Join(dir, name)
		if _, err := os.Stat(real); err != nil {
			os.Remove(p)
			continue
		}
		script := fmt.Sprintf("#!/bin/sh\nexec %s \"$@\" -idirafter %s -idirafter %s\n", real, filepath.Join(r, "usr", "include", ma), filepath.Join(r, "usr", "include"))
		os.WriteFile(p, []byte(script), 0o755)
	}
	// git looks for its subcommands (submodule, remote-https) and templates in /usr, where Debian's package put them,
	// not where it was unpacked: tell it.
	real, p := filepath.Join(r, "usr", "bin", "git"), filepath.Join(dir, "git")
	if _, err := os.Stat(real); err != nil {
		os.Remove(p)
		return
	}
	script := fmt.Sprintf("#!/bin/sh\nGIT_EXEC_PATH=%s GIT_TEMPLATE_DIR=%s exec %s \"$@\"\n",
		filepath.Join(r, "usr", "lib", "git-core"), filepath.Join(r, "usr", "share", "git-core", "templates"), real)
	os.WriteFile(p, []byte(script), 0o755)
}

// installCommand puts nook-tools on jobs' PATH: this binary, which acts as the command when called by that name.
func (t tools) installCommand() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	bin := filepath.Join(t.dir, "bin")
	os.MkdirAll(bin, 0o755)
	p := filepath.Join(bin, "nook-tools")
	os.Remove(p)
	return os.Symlink(self, p)
}

// toolsCommand is `nook-tools add PKG...` in a job.
func toolsCommand(args []string) error {
	dir := os.Getenv("NOOK_TOOLS")
	if dir == "" {
		return errors.New("nook-tools runs in a job on a nook runner")
	}
	t := tools{dir: filepath.Dir(dir), status: os.Getenv("NOOK_TOOLS_STATUS")}
	if len(args) < 2 || args[0] != "add" {
		return errors.New("usage: nook-tools add PACKAGE... (Debian packages, unpacked into the runners' shared tools folder)")
	}
	if err := t.add(args[1:]); err != nil {
		return err
	}
	// a JDK added now: later steps get JAVA_HOME and its libraries
	if j := t.javaHome(); j != "" && os.Getenv("JAVA_HOME") != j {
		if f := os.Getenv("GITHUB_ENV"); f != "" {
			if fh, err := os.OpenFile(f, os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
				for _, kv := range t.env(os.Getenv("PATH")) {
					if strings.HasPrefix(kv, "JAVA_HOME=") || strings.HasPrefix(kv, "LD_LIBRARY_PATH=") {
						fmt.Fprintln(fh, kv)
					}
				}
				fh.Close()
			}
		}
	}
	fmt.Printf("nook-tools: %s ready\n", strings.Join(args[1:], " "))
	return nil
}
