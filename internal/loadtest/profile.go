package loadtest

import "time"

type Profile struct {
	Name            string
	Users           int
	Spaces          int
	MembersPerSpace int
	DocsPerSpace    int
	BoardsPerSpace  int
	CardsPerBoard   int
	LevelDuration   time.Duration
}

var profiles = []Profile{
	{Name: "smoke", Users: 4, Spaces: 3, MembersPerSpace: 3, DocsPerSpace: 10, BoardsPerSpace: 1, CardsPerBoard: 3, LevelDuration: 2 * time.Second},
	{Name: "small", Users: 20, Spaces: 10, MembersPerSpace: 8, DocsPerSpace: 50, BoardsPerSpace: 1, CardsPerBoard: 5, LevelDuration: 10 * time.Second},
	{Name: "medium", Users: 50, Spaces: 100, MembersPerSpace: 10, DocsPerSpace: 500, BoardsPerSpace: 2, CardsPerBoard: 10, LevelDuration: 20 * time.Second},
	{Name: "large", Users: 200, Spaces: 300, MembersPerSpace: 20, DocsPerSpace: 500, BoardsPerSpace: 2, CardsPerBoard: 10, LevelDuration: 30 * time.Second},
}

func LookupProfile(name string) (Profile, bool) {
	for _, p := range profiles {
		if p.Name == name {
			return p, true
		}
	}
	return Profile{}, false
}

func ProfileNames() []string {
	names := make([]string, 0, len(profiles))
	for _, p := range profiles {
		names = append(names, p.Name)
	}
	return names
}
