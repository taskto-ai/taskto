package publish

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"taskto.ai/taskto/internal/serverkey"
)

func TestUnlockCookieIsBoundToPublicationHashAndExpiry(t *testing.T) {
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{key: key}
	check := func(id int64, hash string, expiry int64, nameID int64, signedHash string) bool {
		r := httptest.NewRequest(http.MethodGet, "/api/public/p/token", nil)
		r.AddCookie(&http.Cookie{Name: fmt.Sprintf("taskto_pub_%d", nameID), Value: fmt.Sprintf("%d.%s", expiry, s.cookieMAC(nameID, signedHash, expiry)), Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		return s.cookieValid(r, id, hash)
	}
	future := time.Now().Add(12*time.Hour - time.Second).Unix()
	if !check(1, "hash", future, 1, "hash") {
		t.Fatal("valid cookie rejected")
	}
	if check(2, "hash", future, 1, "hash") || check(1, "new hash", future, 1, "hash") || check(1, "hash", time.Now().Add(-time.Second).Unix(), 1, "hash") {
		t.Fatal("invalid cookie accepted")
	}
}
