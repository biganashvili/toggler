package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// argonParams are argon2id cost settings. They are stored in each hash, so
// they can be raised later without breaking existing passwords.
type argonParams struct {
	Iterations uint32
	MemoryKiB  uint32
	Threads    uint8
}

// defaultArgon is RFC 9106's second recommended option: t=3, 64 MiB, 4 lanes.
var defaultArgon = argonParams{Iterations: 3, MemoryKiB: 64 * 1024, Threads: 4}

const (
	argonKeyLen  = 32
	argonSaltLen = 16
)

// phcBase64 is the unpadded base64 the PHC string format uses.
var phcBase64 = base64.RawStdEncoding

// hashSlots caps how many argon2id computations run at once. Each takes
// 64 MiB, so a burst of logins can't exhaust memory.
var hashSlots = make(chan struct{}, 4)

func argonKey(ctx context.Context, password string, salt []byte, p argonParams) ([]byte, error) {
	select {
	case hashSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-hashSlots }()
	return argon2.IDKey([]byte(password), salt, p.Iterations, p.MemoryKiB, p.Threads, argonKeyLen), nil
}

// hashPassword returns an argon2id hash in PHC string format:
// $argon2id$v=19$m=65536,t=3,p=4$<salt>$<hash>
func hashPassword(ctx context.Context, password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	p := defaultArgon
	key, err := argonKey(ctx, password, salt, p)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.MemoryKiB, p.Iterations, p.Threads,
		phcBase64.EncodeToString(salt), phcBase64.EncodeToString(key)), nil
}

// checkPassword reports whether password matches a hash made by hashPassword,
// using the parameters stored in the hash.
func checkPassword(ctx context.Context, hash, password string) (bool, error) {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("not an argon2id hash")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("unsupported argon2 version")
	}
	var p argonParams
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.MemoryKiB, &p.Iterations, &p.Threads); err != nil {
		return false, fmt.Errorf("bad argon2 parameters: %w", err)
	}
	salt, err := phcBase64.DecodeString(parts[4])
	if err != nil {
		return false, err
	}
	want, err := phcBase64.DecodeString(parts[5])
	if err != nil {
		return false, err
	}
	if len(want) != argonKeyLen {
		return false, errors.New("unexpected argon2id key length")
	}
	got, err := argonKey(ctx, password, salt, p)
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
