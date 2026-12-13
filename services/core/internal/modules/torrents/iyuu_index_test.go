package torrents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestIYUUIndexMetainfoPreservesInfoAndOmitsAnnounce(t *testing.T) {
	raw := validSingleFixture("example.bin", 5, 16*1024)
	parsed := mustParseV1(t, raw, ValidationProfileStrictUpload)
	descriptor := StoredObjectDescriptor{SHA256: ObjectSHA256(sha256.Sum256(raw)), ByteLength: int64(len(raw))}
	key := TorrentObjectKey(descriptor.SHA256)
	store := newMemoryObjectStore("index-primary")
	store.objects[key] = raw
	registry, err := NewStoreRegistry(store)
	if err != nil {
		t.Fatal(err)
	}
	service := &TorrentDownloadService{
		stores: registry,
		repository: &torrentDownloadRepositoryFixture{source: TorrentDownloadSource{
			TorrentID: 42, ObjectID: uuid.New(), Descriptor: descriptor,
			InfoOffset: parsed.InfoOffset, InfoLength: parsed.InfoLength,
			Locations: []TorrentDownloadLocation{{
				ID: uuid.New(), BackendID: store.BackendID(), ObjectKey: key,
				State: StorageLocationVerified, Descriptor: descriptor, VerifiedAt: time.Now(),
			}},
		}},
	}
	got, err := service.IYUUIndexMetainfo(context.Background(), 42, parsed.InfoHashV1)
	if err != nil {
		t.Fatal(err)
	}
	info := raw[parsed.InfoOffset : parsed.InfoOffset+parsed.InfoLength]
	if !bytes.Equal(got, append(append([]byte("d4:info"), info...), 'e')) {
		t.Fatal("index response must contain only the original info dictionary")
	}
	stale := parsed.InfoHashV1
	stale[0] ^= 0xff
	if _, err := service.IYUUIndexMetainfo(context.Background(), 42, stale); !errors.Is(err, ErrTorrentDownloadNotFound) {
		t.Fatalf("stale candidate error = %v", err)
	}
}
