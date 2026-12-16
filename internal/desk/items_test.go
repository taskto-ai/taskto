package desk

import (
	"errors"
	"strings"
	"testing"
)

func TestDeskItemsArePrivateAndRecheckAccess(t *testing.T) {
	db, s := deskService(t)
	ctx := t.Context()
	other := addUser(t, db, "other@example.test")
	join(t, db, 1, other)
	w := addWorkspace(t, db, "Another")
	join(t, db, w, 1)
	if _, err := db.Exec(`INSERT INTO conversations(id,workspace_id,owner_id,agent_id,title) VALUES(10,1,2,10,'Review'),(11,2,1,11,'Elsewhere');
 INSERT INTO conversation_members(conversation_id,user_id,role) VALUES(10,1,'viewer');
 INSERT INTO spaces(id,workspace_id,kind,name) VALUES(12,1,'shared','Office');
 INSERT INTO space_members(space_id,user_id,role) VALUES(12,1,'viewer');
 INSERT INTO apps(id,space_id,name,definition) VALUES(20,12,'Orders','{}');`); err != nil {
		t.Fatal(err)
	}
	d, err := s.Create(ctx, 1, 1, "Launch", nil)
	if err != nil {
		t.Fatal(err)
	}
	blue := "blue"
	for _, who := range [][2]int64{{1, other}, {w, 1}} {
		for _, body := range []*DeskEdit{nil, {Color: &blue}, {Add: &DeskTarget{Space: 12, Folder: "notes"}}, {Remove: 1}} {
			if _, err := s.items(ctx, who[0], who[1], d.ID, body); !errors.Is(err, ErrNotFound) {
				t.Fatalf("foreign access %v: %v", who, err)
			}
		}
	}
	change := func(edit DeskEdit, want error) {
		t.Helper()
		if _, err := s.items(ctx, 1, 1, d.ID, &edit); !errors.Is(err, want) {
			t.Fatalf("change %+v: %v want %v", edit, err, want)
		}
	}
	bad := "url()"
	change(DeskEdit{Color: &bad}, ErrNotFound)
	for _, v := range []DeskTarget{{Conversation: 11}, {Conversation: 10, Space: 12}, {Space: 2, Folder: "notes"}, {Space: 3, Folder: "notes"}, {Space: 12, Folder: "a/../b"}, {Space: 12, Folder: ".git/config"}, {Space: 12, App: 21}, {Space: 12, App: 20, Folder: "notes"}} {
		change(DeskEdit{Add: &v}, ErrNotFound)
	}
	change(DeskEdit{Color: &blue}, nil)
	targets := []DeskTarget{{Conversation: 10}, {Space: 12, Folder: "notes/2026"}, {Space: 12, App: 20}}
	for _, v := range targets {
		change(DeskEdit{Add: &v}, nil)
		change(DeskEdit{Add: &v}, nil)
	}
	load := func(n int) DeskItems {
		t.Helper()
		got, err := New(db).items(ctx, 1, 1, d.ID, nil)
		if err != nil || len(got.Items) != n || got.Color != blue {
			t.Fatalf("items = %+v %v", got, err)
		}
		return got
	}
	got := load(3)
	exported, err := s.Export(ctx, 1, 1)
	if err != nil || len(exported) != 1 || exported[0].Contents == nil || len(exported[0].Contents.Items) != 3 {
		t.Fatalf("export %+v %v", exported, err)
	}
	for i, item := range exported[0].Contents.Items {
		if item.Target == nil || *item.Target != targets[2-i] || item.Title != "" {
			t.Fatalf("export should retain the link without a title: %+v", item)
		}
	}
	for i, item := range got.Items {
		if item.Target == nil || *item.Target != targets[2-i] || item.Title == "" {
			t.Fatalf("item %+v", item)
		}
	}
	if _, err := db.Exec("DELETE FROM conversation_members; DELETE FROM space_members"); err != nil {
		t.Fatal(err)
	}
	for _, v := range targets {
		change(DeskEdit{Add: &v}, ErrNotFound)
	}
	for _, item := range load(3).Items {
		if item.Target != nil || item.Title != "" || item.Personal {
			t.Fatalf("leaked %+v", item)
		}
		change(DeskEdit{Remove: item.ID}, nil)
	}
	load(0)
	change(DeskEdit{Add: &DeskTarget{Space: 1, Folder: "notes"}}, nil)
	if err := s.Delete(ctx, 1, 1, d.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM desk_items").Scan(&n); err != nil || n != 0 {
		t.Fatalf("orphan %d: %v", n, err)
	}
}

func TestDeskRefusesAFolderLinkTheDeskCouldNotOpen(t *testing.T) {
	db, s := deskService(t)
	ctx := t.Context()
	if _, err := db.Exec(`INSERT INTO spaces(id,workspace_id,kind,name) VALUES(12,1,'shared','Office');
 INSERT INTO space_members(space_id,user_id,role) VALUES(12,1,'editor');`); err != nil {
		t.Fatal(err)
	}
	d, err := s.Create(ctx, 1, 1, "Launch", nil)
	if err != nil {
		t.Fatal(err)
	}
	add := func(folder string) error {
		_, err := s.items(ctx, 1, 1, d.ID, &DeskEdit{Add: &DeskTarget{Space: 12, Folder: folder}})
		return err
	}
	var bad *layoutInvalid
	long := strings.Repeat(strings.Repeat("a", 100)+"/", 6) + "end"
	if err := add(long); !errors.As(err, &bad) || bad.reason != "invalid_folder" {
		t.Fatalf("long folder: %v", err)
	}
	if err := add(strings.Repeat(strings.Repeat("é", 40)+"/", 3) + "end"); !errors.As(err, &bad) || bad.reason != "invalid_folder" {
		t.Fatalf("long encoded folder: %v", err)
	}
	if err := add(strings.Repeat("a", 200)); err != nil {
		t.Fatalf("folder that fits: %v", err)
	}
	got, err := s.items(ctx, 1, 1, d.ID, nil)
	if err != nil || len(got.Items) != 1 {
		t.Fatalf("items %+v %v", got, err)
	}
}
