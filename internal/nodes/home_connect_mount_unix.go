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
	return newHomeConnection(o.Account.Identity, settings)
}
