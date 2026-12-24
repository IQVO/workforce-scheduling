//go:build integration

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

func grant(b *booted, associate string) error {
	_, err := b.uc.Profiles.GrantQualification(context.Background(), usecases.GrantQualificationCmd{AssociateId: associate, Qualification: "PICK", ValidFrom: "2026-01-01"})
	return err
}

// restRecord is the stored answer of a REST request that carried key.
func restRecord(key string) repository.IdempotencyRecord {
	return repository.IdempotencyRecord{Key: key, Fingerprint: "rest", Status: 201, ContentType: "application/json", Body: []byte("{}"), CreatedAt: time.Now().UTC()}
}

// storedKey is the key a call is stored under (ADR 0015 decision 13): "mcp:" and the SHA-256 of the tool and the key.
func storedKey(tool, key string) string {
	sum := sha256.Sum256([]byte(tool + "\n" + key))
	return "mcp:" + hex.EncodeToString(sum[:])
}
