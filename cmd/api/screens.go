package main

import (
	"fmt"

	"nilswitt.dev/tmd-kit/screentoken"

	"nilswitt.dev/tmd-api/internal/config"
	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// addScreens adds the screens and the key their overlay tokens are signed
// with. A cache has screens of its own, but neither patients nor an audit
// log to write.
func (w *wiring) addScreens(self identity, d *httpdelivery.Deps) error {
	issuer, err := screentoken.NewIssuer(self.key)
	if err != nil {
		return fmt.Errorf("screen tokens: %w", err)
	}

	if d.ScreenKey, err = screentoken.KeyHandler(self.key); err != nil {
		return fmt.Errorf("screen tokens: %w", err)
	}

	isCache := w.cfg.Instance.Role == config.RoleCache
	screens := usecase.NewScreenService(usecase.ScreenDeps{
		Screens: postgres.NewScreenRepository(w.pool, !isCache), Access: w.access.identity, Missions: w.services.missions,
		Tokens: issuer, LinkMaxDuration: w.cfg.ScreenLinkMaxDuration, NoPatients: isCache, Log: w.log,
	})
	w.start(screens.Run)

	d.Screens = screens

	return nil
}
