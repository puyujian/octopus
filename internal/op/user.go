package op

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/bestruirui/octopus/internal/apperror"
	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/utils/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const initialPasswordEnvVar = "OCTOPUS_INITIAL_PASSWORD"

var (
	userCache   model.User
	userCacheMu sync.RWMutex
)

func UserInit() error {
	var loaded model.User
	if err := db.GetDB().First(&loaded).Error; err == nil {
		userCacheMu.Lock()
		userCache = loaded
		userCacheMu.Unlock()
		if loaded.ComparePassword("admin") == nil {
			log.Warnf("SECURITY WARNING: account %q is still using the default password \"admin\"; please change it immediately", loaded.Username)
		}
		return nil
	}

	initialPassword := strings.TrimSpace(os.Getenv(initialPasswordEnvVar))
	fromEnv := initialPassword != ""
	if !fromEnv {
		generated, err := generateInitialPassword(16)
		if err != nil {
			return fmt.Errorf("failed to generate initial admin password: %w", err)
		}
		initialPassword = generated
	}

	newUser := model.User{
		Username: "admin",
		Password: initialPassword,
	}
	if err := newUser.HashPassword(); err != nil {
		return err
	}
	if err := db.GetDB().Create(&newUser).Error; err != nil {
		return err
	}

	userCacheMu.Lock()
	userCache = newUser
	userCacheMu.Unlock()

	if fromEnv {
		log.Infof("initial user %q created using %s", newUser.Username, initialPasswordEnvVar)
	} else {
		log.Warnf("initial user %q created with one-time generated password: %s (please log in and change it immediately)", newUser.Username, initialPassword)
	}
	return nil
}

// UserChangePassword updates the admin password and atomically rotates the
// persisted jwt_secret inside the same DB transaction so previously issued JWTs
// are immediately invalidated once the caller applies the returned secret.
func UserChangePassword(oldPassword, newPassword string) (string, error) {
	userCacheMu.Lock()
	defer userCacheMu.Unlock()

	if err := userCache.ComparePassword(oldPassword); err != nil {
		return "", apperror.Wrap(apperror.CodeAuthPasswordIncorrect, "incorrect old password", err).WithStatus(http.StatusBadRequest)
	}

	updated := userCache
	updated.Password = newPassword
	if err := updated.HashPassword(); err != nil {
		return "", fmt.Errorf("failed to hash new password: %w", err)
	}

	newSecret, err := generateRandomJWTSecret()
	if err != nil {
		return "", fmt.Errorf("failed to generate rotated JWT secret: %w", err)
	}

	err = db.GetDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&updated).Update("password", updated.Password).Error; err != nil {
			return fmt.Errorf("failed to update password: %w", err)
		}
		secretSetting := model.Setting{
			Key:   model.SettingKeyJWTSecret,
			Value: newSecret,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "key"}},
			DoUpdates: clause.AssignmentColumns([]string{"value"}),
		}).Create(&secretSetting).Error; err != nil {
			return fmt.Errorf("failed to rotate jwt secret: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}

	userCache = updated
	settingCache.Set(model.SettingKeyJWTSecret, newSecret)
	return newSecret, nil
}

func UserChangeUsername(newUsername string) error {
	userCacheMu.Lock()
	defer userCacheMu.Unlock()

	if userCache.Username == newUsername {
		return fmt.Errorf("new username is the same as the old username")
	}
	updated := userCache
	updated.Username = newUsername
	if err := db.GetDB().Model(&updated).Update("username", updated.Username).Error; err != nil {
		return fmt.Errorf("failed to update username: %w", err)
	}
	userCache = updated
	return nil
}

func UserVerify(username, password string) error {
	userCacheMu.RLock()
	current := userCache
	userCacheMu.RUnlock()

	if username != current.Username {
		return fmt.Errorf("incorrect username")
	}
	if err := current.ComparePassword(password); err != nil {
		return fmt.Errorf("incorrect password")
	}
	return nil
}

func UserGet() model.User {
	userCacheMu.RLock()
	defer userCacheMu.RUnlock()
	return userCache
}

func generateRandomJWTSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func generateInitialPassword(length int) (string, error) {
	const charset = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	out := make([]byte, length)
	maxI := big.NewInt(int64(len(charset)))
	for i := range out {
		n, err := rand.Int(rand.Reader, maxI)
		if err != nil {
			return "", err
		}
		out[i] = charset[n.Int64()]
	}
	return string(out), nil
}
