package auth

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

const testPassword = "correct horse battery staple"

func TestHashPasswordThenVerify(t *testing.T) {
	hash, err := HashPassword(testPassword)
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}

	ok, needsRehash, err := VerifyPassword(testPassword, hash)
	if err != nil {
		t.Fatalf("VerifyPassword() error = %v", err)
	}
	if !ok {
		t.Fatal("VerifyPassword() = false for the correct password")
	}
	if needsRehash {
		t.Error("VerifyPassword() asked to rehash a current-defaults hash")
	}
}

func TestHashPasswordEncodesCurrentParameters(t *testing.T) {
	hash, err := HashPassword(testPassword)
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}

	wantPrefix := "$argon2id$v=19$m=19456,t=2,p=1$"
	if !strings.HasPrefix(hash, wantPrefix) {
		t.Errorf("hash = %q, want prefix %q", hash, wantPrefix)
	}
}

func TestHashPasswordIsSalted(t *testing.T) {
	first, err := HashPassword(testPassword)
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	second, err := HashPassword(testPassword)
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}

	if first == second {
		t.Fatal("two hashes of the same password are identical; salt is not random")
	}
	for _, hash := range []string{first, second} {
		if ok, _, err := VerifyPassword(testPassword, hash); err != nil || !ok {
			t.Fatalf("VerifyPassword() = (%v, %v) for a freshly hashed password", ok, err)
		}
	}
}

func TestVerifyWrongPassword(t *testing.T) {
	hash, err := HashPassword(testPassword)
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}

	ok, needsRehash, err := VerifyPassword("not the password", hash)
	if err != nil {
		t.Fatalf("VerifyPassword() error = %v, want nil for a simple mismatch", err)
	}
	if ok {
		t.Fatal("VerifyPassword() = true for the wrong password")
	}
	if needsRehash {
		t.Error("VerifyPassword() asked to rehash on a failed verification")
	}
}

func TestVerifyOlderArgon2ParamsRehash(t *testing.T) {
	// A weaker/other parameter set stands in for a hash written by an earlier
	// release. It must still verify, and must be flagged for rehashing.
	weak := argon2Params{memory: 8 * 1024, iterations: 1, parallelism: 1, saltLength: 16, keyLength: 32}
	hash, err := hashArgon2id(testPassword, weak)
	if err != nil {
		t.Fatalf("hashArgon2id() error = %v", err)
	}

	ok, needsRehash, err := VerifyPassword(testPassword, hash)
	if err != nil {
		t.Fatalf("VerifyPassword() error = %v", err)
	}
	if !ok {
		t.Fatal("VerifyPassword() = false for an older-params hash")
	}
	if !needsRehash {
		t.Error("VerifyPassword() did not flag an older-params hash for rehashing")
	}
}

func TestVerifyAnotherKeyLengthRehash(t *testing.T) {
	other := defaultParams
	other.keyLength = 16
	hash, err := hashArgon2id(testPassword, other)
	if err != nil {
		t.Fatalf("hashArgon2id() error = %v", err)
	}

	ok, needsRehash, err := VerifyPassword(testPassword, hash)
	if err != nil {
		t.Fatalf("VerifyPassword() error = %v", err)
	}
	if !ok || !needsRehash {
		t.Errorf("VerifyPassword() = (%v, %v), want (true, true)", ok, needsRehash)
	}
}

func TestVerifyBcryptEqualsAndUpgrades(t *testing.T) {
	// MinCost keeps the test fast; cost does not affect the code path.
	bcryptHash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt.GenerateFromPassword() error = %v", err)
	}

	ok, needsRehash, err := VerifyPassword(testPassword, string(bcryptHash))
	if err != nil {
		t.Fatalf("VerifyPassword() error = %v", err)
	}
	if !ok {
		t.Fatal("VerifyPassword() = false for a matching bcrypt hash")
	}
	if !needsRehash {
		t.Fatal("VerifyPassword() did not flag a bcrypt hash for rehashing")
	}

	// The upgrade the caller would store must itself verify with no further
	// rehash.
	upgraded, err := HashPassword(testPassword)
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	ok, needsRehash, err = VerifyPassword(testPassword, upgraded)
	if err != nil || !ok || needsRehash {
		t.Fatalf("upgraded hash VerifyPassword() = (%v, %v, %v), want (true, false, nil)", ok, needsRehash, err)
	}
}

func TestVerifyBcryptWrongPassword(t *testing.T) {
	bcryptHash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt.GenerateFromPassword() error = %v", err)
	}

	ok, needsRehash, err := VerifyPassword("wrong", string(bcryptHash))
	if err != nil {
		t.Fatalf("VerifyPassword() error = %v", err)
	}
	if ok || needsRehash {
		t.Errorf("VerifyPassword() = (%v, %v), want (false, false)", ok, needsRehash)
	}
}

func TestVerifyRejectsMalformed(t *testing.T) {
	tests := []struct {
		name string
		hash string
		want error
	}{
		{name: "empty", hash: "", want: ErrInvalidHash},
		{name: "not a hash", hash: "hunter2", want: ErrInvalidHash},
		{name: "argon2id too few parts", hash: "$argon2id$v=19$m=19456,t=2,p=1$c2FsdA", want: ErrInvalidHash},
		{name: "argon2id wrong scheme", hash: "$argon2i$v=19$m=19456,t=2,p=1$c2FsdA$aGFzaA", want: ErrInvalidHash},
		{name: "argon2id bad params", hash: "$argon2id$v=19$m=x,t=2,p=1$c2FsdA$aGFzaA", want: ErrInvalidHash},
		{name: "argon2id zero memory", hash: "$argon2id$v=19$m=0,t=2,p=1$c2FsdA$aGFzaA", want: ErrInvalidHash},
		{name: "argon2id bad base64", hash: "$argon2id$v=19$m=19456,t=2,p=1$not*base64$aGFzaA", want: ErrInvalidHash},
		{name: "bcrypt truncated", hash: "$2a$10$short", want: ErrInvalidHash},
		{name: "missing version", hash: "$argon2id$v=18$m=19456,t=2,p=1$c2FsdA$aGFzaA", want: ErrIncompatibleVersion},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, needsRehash, err := VerifyPassword(testPassword, tt.hash)
			if !errors.Is(err, tt.want) {
				t.Fatalf("VerifyPassword() error = %v, want %v", err, tt.want)
			}
			if ok || needsRehash {
				t.Errorf("VerifyPassword() = (%v, %v) alongside an error, want (false, false)", ok, needsRehash)
			}
		})
	}
}

func TestVerifyErrorsDoNotLeakSecrets(t *testing.T) {
	secret := "SuperSecret-Password-123"
	_, _, err := VerifyPassword(secret, "")
	if err == nil {
		t.Fatal("VerifyPassword() = nil error for an empty hash")
	}
	if strings.Contains(err.Error(), secret) {
		t.Error("error message contains the password")
	}
}
