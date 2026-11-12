package crypto

import "testing"

func TestCipherRoundTripAndTamper(t *testing.T) {
	c, err := NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c.Encrypt("A1234567")
	if err != nil {
		t.Fatal(err)
	}
	ct2, _ := c.Encrypt("A1234567")
	if string(ct) == string(ct2) {
		t.Fatal("nonce reuse: identical ciphertexts")
	}
	pt, err := c.Decrypt(ct)
	if err != nil || pt != "A1234567" {
		t.Fatalf("decrypt = %q, %v", pt, err)
	}
	ct[len(ct)-1] ^= 1
	if _, err := c.Decrypt(ct); err == nil {
		t.Fatal("tampered ciphertext decrypted")
	}
	if b, _ := c.Encrypt(""); b != nil {
		t.Fatal("empty plaintext should stay NULL")
	}
	if _, err := NewCipher([]byte("short")); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestRandomDigits(t *testing.T) {
	s := RandomDigits(6)
	if len(s) != 6 {
		t.Fatal(s)
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			t.Fatal(s)
		}
	}
}
