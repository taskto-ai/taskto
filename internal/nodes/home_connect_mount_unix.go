//go:build linux || darwin

package nodes

func (o NodeOptions) homeConnection() (*homeConnection, error) {
	if o.HomeState == nil || !o.Account.Valid() {
		return nil, nil
	}
	settings, err := loadHomeConnectionSettings(o.HomeState)
	if err != nil {
		return nil, err
	}
	home, err := newHomeConnection(o.Account.Identity, settings)
	if err != nil {
		return nil, err
	}
	home.paused = o.Paused
	return home, nil
}
