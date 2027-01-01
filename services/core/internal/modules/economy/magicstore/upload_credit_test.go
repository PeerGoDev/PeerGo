package magicstore

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestUploadCreditSettings(t *testing.T) {
	settings := seededSettings(t)
	if got := settings.UploadCredit; got != (UploadCreditItem{Price: 10_000, GiB: 1, MonthlyLimit: 10}) {
		t.Fatalf("legacy settings must leave upload credits disabled: %+v", got)
	}
	settings.UploadCredit = UploadCreditItem{Enabled: true, Price: maximumPrice, GiB: 1024 * 1024, MonthlyLimit: 0}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := DecodeSettings(raw)
	if err != nil || saved.UploadCredit != settings.UploadCredit {
		t.Fatalf("maximum upload with unlimited purchases = %+v, %v", saved.UploadCredit, err)
	}
	for name, change := range map[string]func(*UploadCreditItem){
		"free":           func(item *UploadCreditItem) { item.Price = 0 },
		"overpriced":     func(item *UploadCreditItem) { item.Price++ },
		"zero upload":    func(item *UploadCreditItem) { item.GiB = 0 },
		"over 1024 TiB":  func(item *UploadCreditItem) { item.GiB++ },
		"negative limit": func(item *UploadCreditItem) { item.MonthlyLimit = -1 },
		"excess limit":   func(item *UploadCreditItem) { item.MonthlyLimit = 101 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := settings
			change(&cfg.UploadCredit)
			if _, err := NormalizeSettings(cfg); !errors.Is(err, ErrInput) {
				t.Fatalf("invalid upload settings accepted: %+v, %v", cfg.UploadCredit, err)
			}
		})
	}
}

func TestUploadCreditRequiresConfirmedPriceAndSize(t *testing.T) {
	price, gib := int64(1234), 1024
	valid := PurchaseCommand{
		RequestID: uuid.New(), ItemKey: ItemUploadCredit, Quantity: 100,
		ExpectedUnitPrice: &price, ExpectedUploadGiB: &gib,
	}
	if !valid.validRequest() {
		t.Fatal("confirmed upload credit request was rejected")
	}
	for name, change := range map[string]func(*PurchaseCommand){
		"no unit price": func(c *PurchaseCommand) { c.ExpectedUnitPrice = nil },
		"no size":       func(c *PurchaseCommand) { c.ExpectedUploadGiB = nil },
		"zero size":     func(c *PurchaseCommand) { c.ExpectedUploadGiB = new(int) },
		"style":         func(c *PurchaseCommand) { c.StyleKey = "teal" },
		"wrong item":    func(c *PurchaseCommand) { c.ItemKey = ItemVIP },
		"too many":      func(c *PurchaseCommand) { c.Quantity++ },
	} {
		t.Run(name, func(t *testing.T) {
			command := valid
			change(&command)
			if command.validRequest() {
				t.Fatal("invalid upload credit request accepted")
			}
		})
	}
}
