package democompany

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
)

type Company struct {
	Name      string    `json:"name"`
	Presenter string    `json:"presenter"`
	People    []Person  `json:"people"`
	SpaceKeys []string  `json:"spaces"`
	Skills    []string  `json:"skills"`
	Routines  []Routine `json:"routines"`
	Hidden    []Hidden  `json:"hidden"`
	Spaces    []Space   `json:"-"`
	files     fs.FS
}

type Person struct {
	Key   string   `json:"key"`
	Name  string   `json:"name"`
	Email string   `json:"email"`
	Role  string   `json:"role"`
	Home  []Widget `json:"home"`
}

type Widget struct {
	App    string `json:"app"`
	Widget string `json:"widget"`
	Pin    bool   `json:"pin"`
}

type Routine struct {
	By       string         `json:"by"`
	Title    string         `json:"title"`
	Prompt   string         `json:"prompt"`
	Calendar map[string]any `json:"calendar"`
}

type Hidden struct {
	Person string `json:"person"`
	Space  string `json:"space"`
}

type Space struct {
	Key     string            `json:"-"`
	Name    string            `json:"name"`
	Author  string            `json:"author"`
	Members map[string]string `json:"members"`
	Docs    []Doc             `json:"docs"`
	Boards  []Board           `json:"boards"`
	Apps    []App             `json:"apps"`
}

type Doc struct {
	File   string `json:"file"`
	Path   string `json:"path"`
	By     string `json:"by"`
	Pinned bool   `json:"pinned"`
}

type Board struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Cards []Card `json:"cards"`
}

type Card struct {
	Title    string    `json:"title"`
	Body     string    `json:"body"`
	Column   string    `json:"column"`
	By       string    `json:"by"`
	Assignee string    `json:"assignee"`
	Due      string    `json:"due"`
	Labels   []string  `json:"labels"`
	Blocked  string    `json:"blocked"`
	Docs     []string  `json:"docs"`
	Comments []Comment `json:"comments"`
}

type Comment struct {
	By   string `json:"by"`
	Body string `json:"body"`
}

type App struct {
	Key      string              `json:"key"`
	Template string              `json:"template"`
	Gallery  string              `json:"gallery"`
	By       string              `json:"by"`
	Board    string              `json:"board"`
	Roles    map[string][]string `json:"roles"`
	Add      string              `json:"add"`
	Records  []Record            `json:"records"`
}

type Record struct {
	By     string         `json:"by"`
	Fields map[string]any `json:"fields"`
	Then   []Step         `json:"then"`
}

type Step struct {
	Action string         `json:"action"`
	Fields map[string]any `json:"fields"`
}

func readStrict(files fs.FS, name string, out any) error {
	raw, err := fs.ReadFile(files, name)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: more than one JSON value", name)
	}
	return nil
}

func Read(files fs.FS) (*Company, error) {
	c := &Company{files: files}
	if err := readStrict(files, "company.json", c); err != nil {
		return nil, err
	}
	for _, key := range c.SpaceKeys {
		space := Space{Key: key}
		if err := readStrict(files, path.Join(key, "space.json"), &space); err != nil {
			return nil, err
		}
		c.Spaces = append(c.Spaces, space)
	}
	return c, c.check()
}

func (c *Company) person(key string) (Person, bool) {
	i := slices.IndexFunc(c.People, func(p Person) bool { return p.Key == key })
	if i < 0 {
		return Person{}, false
	}
	return c.People[i], true
}

func (c *Company) space(key string) (Space, bool) {
	i := slices.IndexFunc(c.Spaces, func(s Space) bool { return s.Key == key })
	if i < 0 {
		return Space{}, false
	}
	return c.Spaces[i], true
}

func (c *Company) check() error {
	presenter, ok := c.person(c.Presenter)
	if !ok || presenter.Role != "admin" {
		return errors.New("company.json: the presenter must be one of the people, with the role admin")
	}
	for _, p := range c.People {
		if !strings.HasSuffix(p.Email, ".example") {
			return fmt.Errorf("%s: an address of the demo company must end in .example, so no mail ever reaches anyone", p.Key)
		}
	}
	for _, s := range c.Spaces {
		if err := c.checkSpace(s); err != nil {
			return fmt.Errorf("%s/space.json: %w", s.Key, err)
		}
	}
	for _, h := range c.Hidden {
		s, known := c.space(h.Space)
		if _, ok := c.person(h.Person); !ok || !known {
			return fmt.Errorf("company.json: %s and %s in hidden must both exist", h.Person, h.Space)
		}
		if _, member := s.Members[h.Person]; member {
			return fmt.Errorf("company.json: %s is a member of %s, which should be hidden from them", h.Person, h.Space)
		}
	}
	return nil
}

func (c *Company) checkSpace(s Space) error {
	writes := func(what, who string) error {
		if who == c.Presenter || s.Members[who] == "editor" {
			return nil
		}
		return fmt.Errorf("%s: %q can't write in this space", what, who)
	}
	if err := writes("author", s.Author); err != nil {
		return err
	}
	for _, d := range s.Docs {
		if err := writes(d.File, s.by(d.By)); err != nil {
			return err
		}
	}
	for _, b := range s.Boards {
		for _, card := range b.Cards {
			if err := writes(card.Title, s.by(card.By)); err != nil {
				return err
			}
			for _, comment := range card.Comments {
				if err := writes(card.Title, comment.By); err != nil {
					return err
				}
			}
		}
	}
	for _, a := range s.Apps {
		if (a.Template == "") == (a.Gallery == "") {
			return fmt.Errorf("%s: an app names a template or a gallery app, one of the two", a.Key)
		}
		if err := writes(a.Key, s.by(a.By)); err != nil {
			return err
		}
		for _, r := range a.Records {
			if err := writes(a.Key, r.by(s.by(a.By))); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s Space) by(who string) string {
	if who == "" {
		return s.Author
	}
	return who
}

func (r Record) by(installer string) string {
	if r.By == "" {
		return installer
	}
	return r.By
}
