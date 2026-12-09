// Package auth owns the parts of authentication the app runs itself: password
// hashing (here), session tokens and the HTTP handlers that tie them together.
// See docs/GO_REWRITE.md, epic E3.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

var (
	// ErrInvalidHash is returned when an encoded password hash is not in a
	// format this package can verify. Its message never contains the hash or
	// the password.
	ErrInvalidHash = errors.New("auth: invalid password hash")

	// ErrIncompatibleVersion is returned when an argon2id hash uses a version
	// this package does not implement.
	ErrIncompatibleVersion = errors.New("auth: incompatible argon2id version")
)

// argon2Params are the tunable inputs to the argon2id KDF. They are encoded
// into the hash string, so a hash produced with older parameters still
// verifies and can be upgraded.
type argon2Params struct {
	memory      uint32 // KiB
	iterations  uint32
	parallelism uint8
	saltLength  uint32
	keyLength   uint32
}

// defaultParams follow the OWASP Argon2id recommendation for a constrained
// machine (19 MiB, t=2, p=1). They are deliberately not secret.
var defaultParams = argon2Params{
	memory:      19 * 1024,
	iterations:  2,
	parallelism: 1,
	saltLength:  16,
	keyLength:   32,
}

// HashPassword returns an argon2id hash of password as a PHC string of the
// form `$argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>`. A fresh random salt is
// used on every call, so hashing the same password twice yields different
// strings.
func HashPassword(password string) (string, error) {
	return hashArgon2id(password, defaultParams)
}

func hashArgon2id(password string, p argon2Params) (string, error) {
	salt := make([]byte, p.saltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: read salt: %w", err)
	}

	key := argon2.IDKey([]byte(password), salt, p.iterations, p.memory, p.parallelism, p.keyLength)

	// RawStdEncoding matches the PHC format (no base64 padding).
	b64 := base64.RawStdEncoding
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		p.memory, p.iterations, p.parallelism,
		b64.EncodeToString(salt), b64.EncodeToString(key),
	), nil
}

// VerifyPassword reports whether password matches encodedHash.
//
// needsRehash is true when encodedHash verified but was produced with
// parameters other than the current defaults, or is a bcrypt hash from an
// import, so the caller should store a fresh HashPassword result.
//
// A simple mismatch returns ok=false with a nil error; only a malformed or
// unsupported hash returns a non-nil error. Neither the password nor the hash
// appears in any returned error.
func VerifyPassword(password, encodedHash string) (ok, needsRehash bool, err error) {
	switch {
	case strings.HasPrefix(encodedHash, "$argon2id$"):
		return verifyArgon2id(password, encodedHash)
	case isBcryptHash(encodedHash):
		return verifyBcrypt(password, encodedHash)
	default:
		return false, false, ErrInvalidHash
	}
}

func verifyArgon2id(password, encodedHash string) (bool, bool, error) {
	p, salt, want, err := parseArgon2id(encodedHash)
	if err != nil {
		return false, false, err
	}

	got := argon2.IDKey([]byte(password), salt, p.iterations, p.memory, p.parallelism, uint32(len(want)))
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return false, false, nil
	}

	needsRehash := p.memory != defaultParams.memory ||
		p.iterations != defaultParams.iterations ||
		p.parallelism != defaultParams.parallelism ||
		uint32(len(want)) != defaultParams.keyLength
	return true, needsRehash, nil
}

// parseArgon2id splits a PHC argon2id string into its parameters, salt and
// expected key. The parameters come from our own database, but they are bounds
// checked so a corrupt row cannot make us allocate an unbounded amount of
// memory.
func parseArgon2id(encoded string) (argon2Params, []byte, []byte, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return argon2Params{}, nil, nil, ErrInvalidHash
	}
	if parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return argon2Params{}, nil, nil, ErrIncompatibleVersion
	}

	var p argon2Params
	for _, field := range strings.Split(parts[3], ",") {
		key, value, found := strings.Cut(field, "=")
		if !found {
			return argon2Params{}, nil, nil, ErrInvalidHash
		}
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return argon2Params{}, nil, nil, ErrInvalidHash
		}
		switch key {
		case "m":
			p.memory = uint32(n)
		case "t":
			p.iterations = uint32(n)
		case "p":
			if n == 0 || n > 255 {
				return argon2Params{}, nil, nil, ErrInvalidHash
			}
			p.parallelism = uint8(n)
		default:
			return argon2Params{}, nil, nil, ErrInvalidHash
		}
	}
	if p.memory == 0 || p.memory > 1<<20 || p.iterations == 0 || p.parallelism == 0 {
		return argon2Params{}, nil, nil, ErrInvalidHash
	}

	salt, err := base64.RawStdEncoding.Strict().DecodeString(parts[4])
	if err != nil || len(salt) == 0 || len(salt) > 64 {
		return argon2Params{}, nil, nil, ErrInvalidHash
	}
	key, err := base64.RawStdEncoding.Strict().DecodeString(parts[5])
	if err != nil || len(key) == 0 || len(key) > 1024 {
		return argon2Params{}, nil, nil, ErrInvalidHash
	}

	p.saltLength = uint32(len(salt))
	p.keyLength = uint32(len(key))
	return p, salt, key, nil
}

// isBcryptHash reports whether s looks like a bcrypt hash ($2a$/$2b$/$2y$).
func isBcryptHash(s string) bool {
	return strings.HasPrefix(s, "$2a$") ||
		strings.HasPrefix(s, "$2b$") ||
		strings.HasPrefix(s, "$2y$")
}

func verifyBcrypt(password, encodedHash string) (bool, bool, error) {
	switch err := bcrypt.CompareHashAndPassword([]byte(encodedHash), []byte(password)); {
	case err == nil:
		// A bcrypt hash means the row was imported (Clerk/Mongo), so the
		// caller should upgrade it to argon2id.
		return true, true, nil
	case errors.Is(err, bcrypt.ErrMismatchedHashAndPassword):
		return false, false, nil
	default:
		return false, false, ErrInvalidHash
	}
}
