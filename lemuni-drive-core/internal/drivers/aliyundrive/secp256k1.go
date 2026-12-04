package aliyundrive

// 阿里云盘网页端的设备会话签名使用 secp256k1 曲线上的 ECDSA。
// Go 标准库不带 secp256k1，这里用 math/big 实现签名所需的最小运算（仿射坐标加法、倍点、标量乘）。
// 设备密钥只用于向阿里云盘声明「这是同一台设备」，不保护用户数据，因此不追求常数时间实现。

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
)

var (
	secpP, _  = new(big.Int).SetString("FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEFFFFFC2F", 16)
	secpN, _  = new(big.Int).SetString("FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141", 16)
	secpGx, _ = new(big.Int).SetString("79BE667EF9DCBBAC55A06295CE870B07029BFCDB2DCE28D959F2815B16F81798", 16)
	secpGy, _ = new(big.Int).SetString("483ADA7726A3C4655DA4FBFC0E1108A8FD17B448A68554199C47D08FFB10D4B8", 16)
	secpHalfN = new(big.Int).Rsh(secpN, 1)
)

// ecPoint 是曲线上的点；inf 表示无穷远点。
type ecPoint struct {
	x, y *big.Int
	inf  bool
}

func secpG() ecPoint { return ecPoint{x: new(big.Int).Set(secpGx), y: new(big.Int).Set(secpGy)} }

func modP(v *big.Int) *big.Int { return v.Mod(v, secpP) }

func ecAdd(a, b ecPoint) ecPoint {
	if a.inf {
		return b
	}
	if b.inf {
		return a
	}
	var lambda *big.Int
	if a.x.Cmp(b.x) == 0 {
		if modP(new(big.Int).Add(a.y, b.y)).Sign() == 0 {
			return ecPoint{inf: true}
		}
		// 倍点：λ = 3x² / 2y（曲线 a = 0）
		num := new(big.Int).Mul(a.x, a.x)
		num.Mul(num, big.NewInt(3))
		den := new(big.Int).Lsh(a.y, 1)
		den.ModInverse(modP(den), secpP)
		lambda = modP(num.Mul(num, den))
	} else {
		num := modP(new(big.Int).Sub(b.y, a.y))
		den := modP(new(big.Int).Sub(b.x, a.x))
		den.ModInverse(den, secpP)
		lambda = modP(num.Mul(num, den))
	}
	x := new(big.Int).Mul(lambda, lambda)
	x.Sub(x, a.x)
	x.Sub(x, b.x)
	modP(x)
	y := new(big.Int).Sub(a.x, x)
	y.Mul(y, lambda)
	y.Sub(y, a.y)
	modP(y)
	return ecPoint{x: x, y: y}
}

func ecMul(p ecPoint, k *big.Int) ecPoint {
	r := ecPoint{inf: true}
	add := p
	for i := 0; i < k.BitLen(); i++ {
		if k.Bit(i) == 1 {
			r = ecAdd(r, add)
		}
		add = ecAdd(add, add)
	}
	return r
}

// deviceKey 是设备会话的私钥。
type deviceKey struct {
	d   *big.Int
	pub ecPoint
}

// parseDeviceKey 从 64 位十六进制解析私钥。
func parseDeviceKey(h string) (*deviceKey, error) {
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != 32 {
		return nil, errors.New("设备密钥格式错误")
	}
	d := new(big.Int).SetBytes(b)
	if d.Sign() == 0 || d.Cmp(secpN) >= 0 {
		return nil, errors.New("设备密钥超出范围")
	}
	return &deviceKey{d: d, pub: ecMul(secpG(), d)}, nil
}

// newDeviceKey 随机生成一个私钥，返回十六进制形式。
func newDeviceKey() (string, error) {
	for i := 0; i < 16; i++ {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		d := new(big.Int).SetBytes(b)
		if d.Sign() > 0 && d.Cmp(secpN) < 0 {
			return hex.EncodeToString(b), nil
		}
	}
	return "", errors.New("无法生成设备密钥")
}

func pad32(v *big.Int) []byte {
	out := make([]byte, 32)
	v.FillBytes(out)
	return out
}

// pubHex 返回公钥的十六进制形式：X、Y 各 32 字节大端拼接（不带 04 前缀，与网页端一致）。
func (k *deviceKey) pubHex() string {
	return hex.EncodeToString(append(pad32(k.pub.x), pad32(k.pub.y)...))
}

// sign 对 sha256(msg) 签名，返回 r(32) || s(32) || v(1) 的十六进制，s 取低半区。
func (k *deviceKey) sign(msg string) (string, error) {
	h := sha256.Sum256([]byte(msg))
	z := new(big.Int).SetBytes(h[:])
	for i := 0; i < 64; i++ {
		kb := make([]byte, 32)
		if _, err := rand.Read(kb); err != nil {
			return "", err
		}
		nonce := new(big.Int).SetBytes(kb)
		if nonce.Sign() == 0 || nonce.Cmp(secpN) >= 0 {
			continue
		}
		R := ecMul(secpG(), nonce)
		if R.inf {
			continue
		}
		r := new(big.Int).Mod(R.x, secpN)
		if r.Sign() == 0 {
			continue
		}
		recid := byte(R.y.Bit(0))
		if R.x.Cmp(secpN) >= 0 {
			recid |= 2
		}
		s := new(big.Int).Mul(r, k.d)
		s.Add(s, z)
		s.Mul(s, new(big.Int).ModInverse(nonce, secpN))
		s.Mod(s, secpN)
		if s.Sign() == 0 {
			continue
		}
		if s.Cmp(secpHalfN) > 0 {
			s.Sub(secpN, s)
			recid ^= 1
		}
		out := append(pad32(r), pad32(s)...)
		out = append(out, recid)
		return hex.EncodeToString(out), nil
	}
	return "", fmt.Errorf("签名失败")
}

// verifySig 校验 sign 的输出（测试与自检用）。
func verifySig(pubHex, msg, sigHex string) bool {
	pb, err := hex.DecodeString(pubHex)
	if err != nil || len(pb) != 64 {
		return false
	}
	sb, err := hex.DecodeString(sigHex)
	if err != nil || len(sb) != 65 {
		return false
	}
	pub := ecPoint{x: new(big.Int).SetBytes(pb[:32]), y: new(big.Int).SetBytes(pb[32:])}
	r := new(big.Int).SetBytes(sb[:32])
	s := new(big.Int).SetBytes(sb[32:64])
	if r.Sign() == 0 || s.Sign() == 0 || r.Cmp(secpN) >= 0 || s.Cmp(secpN) >= 0 {
		return false
	}
	h := sha256.Sum256([]byte(msg))
	z := new(big.Int).SetBytes(h[:])
	w := new(big.Int).ModInverse(s, secpN)
	u1 := new(big.Int).Mul(z, w)
	u1.Mod(u1, secpN)
	u2 := new(big.Int).Mul(r, w)
	u2.Mod(u2, secpN)
	pt := ecAdd(ecMul(secpG(), u1), ecMul(pub, u2))
	if pt.inf {
		return false
	}
	return new(big.Int).Mod(pt.x, secpN).Cmp(r) == 0
}
