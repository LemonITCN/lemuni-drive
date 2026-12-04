package selfupdate

// releasePublicKeyB64 是 LemuniDrive 发布签名的 Ed25519 公钥（32 字节，标准 base64）。
//
// 对应私钥只放在 GitHub Secrets LEMUNI_RELEASE_SIGNING_KEY（release.yml 用它签 SHA256SUMS），
// 维护者本机备份在 ~/.lemuni-drive-secrets/release-signing.key。
// 正式发布后永不更换：换了它，已经装好的旧版本就再也无法在线升级。
const releasePublicKeyB64 = "16hESp1tOy3urOUo0kZupKykBmwCAx0z321LMnCfAUo="
