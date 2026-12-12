package secret

import "testing"

func TestSealOpenRoundTrip(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	box, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{"", "ghp_abc123", "vk-很长的中文 token with spaces"} {
		sealed, err := box.Seal(in)
		if err != nil {
			t.Fatalf("seal %q: %v", in, err)
		}
		if in != "" && sealed == in {
			t.Fatal("密文与明文相同")
		}
		got, err := box.Open(sealed)
		if err != nil {
			t.Fatalf("open %q: %v", sealed, err)
		}
		if got != in {
			t.Fatalf("round trip: want %q got %q", in, got)
		}
	}
}

func TestSealIsNonDeterministic(t *testing.T) {
	box, _ := New(make([]byte, 32))
	a, _ := box.Seal("same")
	b, _ := box.Seal("same")
	if a == b {
		t.Fatal("同一明文两次加密应产生不同密文（nonce 随机）")
	}
}

func TestWrongKeyFails(t *testing.T) {
	k1 := make([]byte, 32)
	k2 := make([]byte, 32)
	k2[0] = 1
	box1, _ := New(k1)
	box2, _ := New(k2)
	sealed, _ := box1.Seal("secret")
	if _, err := box2.Open(sealed); err == nil {
		t.Fatal("错误主密钥必须解密失败，而不是返回垃圾")
	}
}

func TestLegacyPlaintextPassthrough(t *testing.T) {
	box, _ := New(make([]byte, 32))
	got, err := box.Open("plain-without-prefix")
	if err != nil || got != "plain-without-prefix" {
		t.Fatalf("无前缀应原样返回, got %q err %v", got, err)
	}
}
