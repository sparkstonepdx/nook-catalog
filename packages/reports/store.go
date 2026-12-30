package main

// One JSON file per problem, data/reports/APP/PROBLEM.json, with its latest reports. A problem is every report from one
// app with the same message. Anyone can send reports, so each app keeps a limited number of problems, and each problem
// a limited number of reports.

import (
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
	reportsKept  = 20
	problemsKept = 200
	buildsKept   = 50
	idLength     = 16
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
func (s *store) add(app string, report Report) (summary Summary, isNews bool, err error) {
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
	} else if err = s.makeRoom(app); err != nil {
		return summary, false, err
	}
	isNewBuild := !contains(known.Builds, report.Build)
	isNews = !exists || (known.Done && isNewBuild)
	if isNews {
		problem.Done = false
	}
	if isNewBuild {
		problem.Builds = latest(append(problem.Builds, report.Build), buildsKept)
	}
	problem.Count++
	problem.Last = report.At
	problem.Reports = append([]Report{report}, problem.Reports...)
	if len(problem.Reports) > reportsKept {
		problem.Reports = problem.Reports[:reportsKept]
	}
	return problem.Summary, isNews, s.write(problem)
}

// makeRoom drops the problem that matters least once an app has as many as it may keep: done ones first, then the one
// that's gone longest without a report. The caller holds the mutex.
func (s *store) makeRoom(app string) error {
	if len(s.apps[app]) < problemsKept {
		return nil
	}
	problems := sorted(s.apps[app])
	return s.drop(app, problems[len(problems)-1].ID)
}

func (s *store) drop(app, id string) error {
	if err := os.Remove(s.path(app, id)); err != nil {
		return err
	}
	delete(s.apps[app], id)
	return nil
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
	return s.write(problem)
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
