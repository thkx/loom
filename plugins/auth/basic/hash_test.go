package basic

import ("testing"; "strings"; "encoding/base64"
 "encoding/hex")

// testIterations 是测试用的小迭代次数——不用 DefaultIterations（10 万次），否则这个包
// 的测试会跑得很慢；安全性强度不是这些测试要验证的东西，派生/验证逻辑本身对不对才是。
const testIterations = 10

func TestHashPasswordProducesDifferentSaltEachTime(t *testing.T) {
	h1, s1, err := HashPassword("correct-password", testIterations)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	h2, s2, err := HashPassword("correct-password", testIterations)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s1 == s2 {
		t.Error("expected different salts for two calls with the same password")
	}
	if h1 == h2 {
		t.Error("expected different hashes for two calls with the same password (different salts)")
	}
}

func TestVerifyPasswordAcceptsCorrectPassword(t *testing.T) {
	hash, salt, err := HashPassword("correct-password", testIterations)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ok, err := VerifyPassword("correct-password", hash, salt, testIterations)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Error("expected the correct password to verify successfully")
	}
}

func TestVerifyPasswordRejectsWrongPassword(t *testing.T) {
	hash, salt, err := HashPassword("correct-password", testIterations)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ok, err := VerifyPassword("wrong-password", hash, salt, testIterations)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Error("expected the wrong password to fail verification")
	}
}

func TestVerifyPasswordRejectsMismatchedIterations(t *testing.T) {
	// 用不同的迭代次数验证应该失败——这不是一个边界情况需要特殊处理，是派生函数本身的
	// 数学性质（迭代次数不同，派生出来的字节串就不同），这个测试只是确认没有意外地
	// 忽略 iterations 参数。
	hash, salt, err := HashPassword("correct-password", testIterations)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ok, err := VerifyPassword("correct-password", hash, salt, testIterations+1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Error("expected verification to fail when iterations don't match what was used to hash")
	}
}

func TestVerifyPasswordRejectsMalformedSalt(t *testing.T) {
	hash, _, err := HashPassword("correct-password", testIterations)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_, err = VerifyPassword("correct-password", hash, "not valid base64!!!", testIterations)
	if err == nil {
		t.Error("expected an error for malformed salt, got nil")
	}
}

func TestVerifyPasswordRejectsMalformedHash(t *testing.T) {
	_, salt, err := HashPassword("correct-password", testIterations)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_, err = VerifyPassword("correct-password", "not valid base64!!!", salt, testIterations)
	if err == nil {
		t.Error("expected an error for malformed hash, got nil")
	}
}

func TestHashPasswordUsesPBKDF2Format(t *testing.T) { h,_,err:=HashPassword("password",testIterations); if err!=nil { t.Fatal(err) }; if !strings.HasPrefix(h,hashPrefix) { t.Fatalf("unexpected hash format: %q",h) } }
func TestVerifyPasswordRejectsInvalidIterationBounds(t *testing.T) { for _,n:=range []int{0,-1,maxIterations+1} { if _, _, err := HashPassword("password", n); err == nil { t.Errorf("HashPassword accepted %d",n) }; if _,err:=VerifyPassword("password",hashPrefix+"AA==",base64.StdEncoding.EncodeToString(make([]byte,saltLen)),n); err==nil { t.Errorf("VerifyPassword accepted %d",n) } } }
func TestVerifyPasswordRejectsLegacyHashFormat(t *testing.T) { if _,err:=VerifyPassword("password",base64.StdEncoding.EncodeToString(make([]byte,keyLen)),base64.StdEncoding.EncodeToString(make([]byte,saltLen)),testIterations); err==nil { t.Fatal("expected legacy hash format to be rejected") } }

func TestVerifyPasswordMatchesPBKDF2SHA256KnownVector(t *testing.T) {
 raw,err:=hex.DecodeString("ef9d5f6add4a5d19f4a7fc92b48f2351ea95bb977642c0071ed4e4010a42cb6c")
 if err!=nil { t.Fatal(err) }
 hash:=hashPrefix+base64.StdEncoding.EncodeToString(raw)
 salt:=base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
 ok,err:=VerifyPassword("password",hash,salt,1)
 if err!=nil { t.Fatal(err) }
 if !ok { t.Fatal("PBKDF2-HMAC-SHA256 known vector did not verify") }
}
