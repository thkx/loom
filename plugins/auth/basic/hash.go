package basic

import (
 "crypto/rand"
 "crypto/sha256"
 "crypto/subtle"
 "crypto/pbkdf2"
 "encoding/base64"
 "fmt"
 "strings"
)

const (
 DefaultIterations = 600000
 maxIterations = 2000000
 saltLen = 16
 keyLen = 32
 hashPrefix = "pbkdf2-sha256$"
)

func HashPassword(password string, iterations int) (hash, salt string, err error) {
 if err := validateIterations(iterations); err != nil { return "", "", err }
 saltBytes := make([]byte, saltLen)
 if _, err := rand.Read(saltBytes); err != nil { return "", "", fmt.Errorf("generate salt: %w", err) }
 derived, err := pbkdf2.Key(sha256.New, []byte(password), saltBytes, iterations, keyLen)
 if err != nil { return "", "", fmt.Errorf("derive password hash: %w", err) }
 return hashPrefix + base64.StdEncoding.EncodeToString(derived), base64.StdEncoding.EncodeToString(saltBytes), nil
}

func VerifyPassword(password, hash, salt string, iterations int) (bool, error) {
 if err := validateIterations(iterations); err != nil { return false, err }
 if !strings.HasPrefix(hash, hashPrefix) { return false, fmt.Errorf("unsupported password hash format") }
 saltBytes, err := base64.StdEncoding.DecodeString(salt)
 if err != nil { return false, fmt.Errorf("decode salt: %w", err) }
 if len(saltBytes) != saltLen { return false, fmt.Errorf("invalid salt length") }
 wantBytes, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(hash, hashPrefix))
 if err != nil { return false, fmt.Errorf("decode password hash: %w", err) }
 if len(wantBytes) != keyLen { return false, fmt.Errorf("invalid password hash length") }
 gotBytes, err := pbkdf2.Key(sha256.New, []byte(password), saltBytes, iterations, keyLen)
 if err != nil { return false, fmt.Errorf("derive password hash: %w", err) }
 return subtle.ConstantTimeCompare(gotBytes, wantBytes) == 1, nil
}

func validateIterations(iterations int) error {
 if iterations < 1 || iterations > maxIterations { return fmt.Errorf("password hash iterations must be between 1 and %d", maxIterations) }
 return nil
}
