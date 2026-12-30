package main

// One JSON file per problem, data/reports/APP/PROBLEM.json, with its latest reports, and their screenshots beside it in
// PROBLEM.screenshots/. A problem is every report from one app with the same message. An open one is never dropped to
// make room: only done ones are, and an app with too many open ones has new ones turned away.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	reportsKept     = 20
	screenshotsKept = 5 // the latest of a problem's
	openKept        = 500
	doneKept        = 200
	buildsKept      = 50
	idLength        = 16
)

type Detail struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Report struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
	Stack   string    `json:"stack,omitempty"`
	Build   string    `json:"build,omitempty"`
	Text    string    `json:"text,omitempty"` // what the person says they were doing
	Details []Detail  `json:"details,omitempty"`
	Log     string    `json:"log,omitempty"`
	// Screenshot is the picture's name in the problem's folder.
	Screenshot string `json:"screenshot,omitempty"`
}

type Summary struct {
	App     string    `json:"app"`
	ID      string    `json:"id"`
	Message string    `json:"message"`
	Count   int       `json:"count"`
	First   time.Time `json:"first"`
	Last    time.Time `json:"last"`
	Builds  []string  `json:"builds"` // the versions it was reported from, in the order they came
	Done    bool      `json:"done"`
}

type Problem struct {
	Summary
	Reports []Report `json:"reports"` // newest first
}

type store struct {
	mutex     sync.Mutex
	directory string
	apps      map[string]map[string]Summary
}

var (
	errNoApp     = errors.New("no such app")
	errNoProblem = errors.New("no such problem")
	errFull      = errors.New("this app has as many open problems as it can: mark some done")
	appPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	idPattern    = regexp.MustCompile(`^[0-9a-f]{16}$`)
	changeable   = regexp.MustCompile(`[0-9]+`)
)

// problemID is the same for messages that differ only in their numbers ("took 812 ms", "took 90 ms").
func problemID(message string) string {
	sum := sha256.Sum256([]byte(changeable.ReplaceAllString(message, "#")))
	return hex.EncodeToString(sum[:])[:idLength]
}

func openStore(directory string) (*store, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, err
	}
	s := &store{directory: directory, apps: map[string]map[string]Summary{}}
	apps, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	for _, app := range apps {
		if !app.IsDir() || !appPattern.MatchString(app.Name()) {
			continue
		}
		s.apps[app.Name()] = map[string]Summary{}
		files, err := os.ReadDir(filepath.Join(directory, app.Name()))
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			id, isProblem := strings.CutSuffix(file.Name(), ".json")
			if !isProblem || !idPattern.MatchString(id) {
				continue
			}
			problem, err := s.read(app.Name(), id)
			if err != nil {
				return nil, err
			}
			s.apps[app.Name()][id] = problem.Summary
		}
	}
	return s, nil
}

func (s *store) path(app, id string) string { return filepath.Join(s.directory, app, id+".json") }

func (s *store) screenshotFolder(app, id string) string {
	return filepath.Join(s.directory, app, id+".screenshots")
}

func (s *store) read(app, id string) (Problem, error) {
	var problem Problem
	content, err := os.ReadFile(s.path(app, id))
	if err != nil {
		return problem, err
	}
	return problem, json.Unmarshal(content, &problem)
}

// write replaces the problem's file whole, so a crash halfway leaves the old one. The caller holds the mutex.
func (s *store) write(problem Problem) error {
	content, err := json.Marshal(problem)
	if err != nil {
		return err
	}
	path := s.path(problem.App, problem.ID)
	if err := os.WriteFile(path+".tmp", content, 0o600); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	s.apps[problem.App][problem.ID] = problem.Summary
	return nil
}

func (s *store) addApp(app string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.apps[app] != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(s.directory, app), 0o700); err != nil {
		return err
	}
	s.apps[app] = map[string]Summary{}
	return nil
}

func (s *store) hasApp(app string) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.apps[app] != nil
}

// add keeps the report, and says whether it's news: a problem not seen before, or one marked done that's back in a
// version it wasn't reported from. An old version still reporting a fixed problem isn't.
func (s *store) add(app string, report Report, screenshot []byte) (summary Summary, isNews bool, err error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.apps[app] == nil {
		return summary, false, errNoApp
	}
	id := problemID(report.Message)
	known, exists := s.apps[app][id]
	problem := Problem{Summary: Summary{App: app, ID: id, Message: report.Message, First: report.At}}
	if exists {
		if problem, err = s.read(app, id); err != nil {
			return summary, false, err
		}
	}
	isNewBuild := !contains(known.Builds, report.Build)
	isNews = !exists || (known.Done && isNewBuild)
	if isNews && s.isFull(app) {
		return summary, false, errFull
	}
	if screenshot != nil {
		if report.Screenshot, err = s.saveScreenshot(app, id, screenshot); err != nil {
			return summary, false, err
		}
	}
	if isNews {
		problem.Done = false
	}
	if isNewBuild {
		problem.Builds = latest(append(problem.Builds, report.Build), buildsKept)
	}
	problem.Count++
	problem.Last = report.At
	problem.Reports = append([]Report{report}, problem.Reports...)
	oldScreenshots := trim(&problem)
	if err = s.write(problem); err != nil {
		return summary, false, err
	}
	for _, name := range oldScreenshots {
		if err = os.Remove(filepath.Join(s.screenshotFolder(app, id), name)); err != nil {
			return summary, false, err
		}
	}
	return problem.Summary, isNews, nil
}

func (s *store) saveScreenshot(app, id string, screenshot []byte) (name string, err error) {
	folder := s.screenshotFolder(app, id)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	name = randomHex(idLength / 2)
	return name, os.WriteFile(filepath.Join(folder, name), screenshot, 0o600)
}

// trim cuts a problem to its latest reports and screenshots, and returns the names of the screenshots it let go.
func trim(problem *Problem) (oldScreenshots []string) {
	screenshots := 0
	for i := range problem.Reports {
		report := &problem.Reports[i]
		if report.Screenshot == "" {
			continue
		}
		screenshots++
		if i >= reportsKept || screenshots > screenshotsKept {
			oldScreenshots = append(oldScreenshots, report.Screenshot)
			report.Screenshot = ""
		}
	}
	problem.Reports = problem.Reports[:min(len(problem.Reports), reportsKept)]
	return oldScreenshots
}

func (s *store) isFull(app string) bool {
	open := 0
	for _, problem := range s.apps[app] {
		if !problem.Done {
			open++
		}
	}
	return open >= openKept
}

// fullApps are the ones turning new problems away.
func (s *store) fullApps() []string {
	var full []string
	for _, app := range s.appNames() {
		s.mutex.Lock()
		if s.isFull(app) {
			full = append(full, app)
		}
		s.mutex.Unlock()
	}
	return full
}

func (s *store) drop(app, id string) error {
	if err := os.Remove(s.path(app, id)); err != nil {
		return err
	}
	delete(s.apps[app], id)
	return os.RemoveAll(s.screenshotFolder(app, id))
}

// dropOldDone keeps the latest of the problems marked done: they're what tells a fixed one that's back from a new one.
func (s *store) dropOldDone(app string) error {
	done := 0
	for _, problem := range sorted(s.apps[app]) {
		if !problem.Done {
			continue
		}
		done++
		if done <= doneKept {
			continue
		}
		if err := s.drop(app, problem.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) screenshot(app, id, name string) ([]byte, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if _, exists := s.apps[app][id]; !exists || !idPattern.MatchString(name) {
		return nil, errNoProblem
	}
	content, err := os.ReadFile(filepath.Join(s.screenshotFolder(app, id), name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errNoProblem
	}
	return content, err
}

func (s *store) problem(app, id string) (Problem, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if _, exists := s.apps[app][id]; !exists {
		return Problem{}, errNoProblem
	}
	return s.read(app, id)
}

func (s *store) setDone(app, id string, done bool) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if _, exists := s.apps[app][id]; !exists {
		return errNoProblem
	}
	problem, err := s.read(app, id)
	if err != nil {
		return err
	}
	problem.Done = done
	if err := s.write(problem); err != nil {
		return err
	}
	return s.dropOldDone(app)
}

func (s *store) remove(app, id string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if _, exists := s.apps[app][id]; !exists {
		return errNoProblem
	}
	return s.drop(app, id)
}

func (s *store) appNames() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	names := make([]string, 0, len(s.apps))
	for name := range s.apps {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// problems lists one app's, or every app's when app is "".
func (s *store) problems(app string) []Summary {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if app != "" {
		return sorted(s.apps[app])
	}
	all := []Summary{}
	for _, problems := range s.apps {
		for _, problem := range problems {
			all = append(all, problem)
		}
	}
	sortSummaries(all)
	return all
}

func sorted(problems map[string]Summary) []Summary {
	list := make([]Summary, 0, len(problems))
	for _, problem := range problems {
		list = append(list, problem)
	}
	sortSummaries(list)
	return list
}

func sortSummaries(list []Summary) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Done != list[j].Done {
			return !list[i].Done
		}
		return list[i].Last.After(list[j].Last)
	})
}

func randomHex(size int) string {
	random := make([]byte, size)
	rand.Read(random)
	return hex.EncodeToString(random)
}

func contains(list []string, wanted string) bool {
	for _, item := range list {
		if item == wanted {
			return true
		}
	}
	return false
}

func latest(list []string, most int) []string {
	return list[max(0, len(list)-most):]
}
