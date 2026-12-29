# Afterglow 零知识密码学、来源签名与离线解密包规范（CRYPTO_SPEC.md）

> **文档状态**：Phase 0 架构基线 **v1.1**（可冻结用于 Golden Test Vectors 实现）  
> **核心原则**：
> 1. 拒绝自研密码学算法；所有正文加密、签名、密钥派生与解密在客户端完成；
> 2. **机密性（AES-256-GCM）**与**来源真实性（Ed25519）**在 MVP 阶段同时到位，防止被入侵的主节点伪造遗书；
> 3. 所有编码、HKDF 上下文与 AAD 拼接规则完全确定化，保证 Go、浏览器 TypeScript 与离线 HTML 解密器 100% 互通。

---

## 1. 算法套件与确定性编码规范（Suite `ag-v1`）

### 1.1 算法清单

| 用途 | 选定算法 | 明确职责与限制 |
| :--- | :--- | :--- |
| **口令密钥派生（KDF）** | **Argon2id**（`m=65536 KiB`, `t=3`, `p=1`, 32-byte salt, 32-byte output） | 用于 Vault 主密码派生 `MasterKEK`（前端 WASM）及服务端登录凭据哈希 |
| **对称认证加密（AEAD）** | **AES-256-GCM**（12-byte CSPRNG nonce + 16-byte auth tag） | 浏览器原生 `Web Crypto API` 零依赖内置，保障离线 HTML 解密器不依赖任何外链库 |
| **子密钥派生（Subkey KDF）** | **HKDF-SHA-256** | 从高熵根秘密派生严格域分离的子密钥，禁止跨用途复用 |
| **来源真实性签名（MVP 必选）** | **Ed25519** | **仅用于签名认证，绝不用于加密**；Owner 签署每份交付包的 `BundleManifest`，防服务端伪造交付物 |
| **秘密共享（Phase 2）** | **GF(256) Shamir's Secret Sharing** | **仅做密钥分割**，配合「分片完整性承诺」防抄写错误与单分片替换（不宣称为完整可验证秘密共享 VSS） |

### 1.2 确定性编码规范（Golden Test Vectors 铁律）

所有跨语言（Go / Browser TS / 离线 HTML）签名与哈希计算均强制遵守以下编码规则：
- **字节编码**：统一使用无填充 **Base64URL**（RFC 4648 §5，`base64.RawURLEncoding`），禁止混用标准 Base64 与 `=` 填充；
- **时间戳**：统一使用 **RFC 3339 UTC 秒级字符串**（例如 `2026-12-22T15:00:00Z`，禁止带纳秒或非 UTC 偏移）；
- **Canonical JSON**：签名对象序列化必须去除多余空白、键名按 UTF-8 字节序严格升序排列、无转义差异（参照 RFC 8785 JCS 子集，字段值仅使用 ASCII/UTF-8 字符串、整数、布尔值与有序数组，禁用浮点数）；
- **长度前缀 AAD 拼接**：凡多字段拼装为 AEAD `AAD` 或签名消息时，统一采用 `uint32_be(len(field_i)) || field_i` 的长度前缀拼接，彻底杜绝边界歧义拼接攻击。

---

## 2. 认证与加密密钥层级（解决离线字典与零知识恢复）

### 2.1 登录认证与 Vault 加密彻底解耦

1. **登录认证凭据（`LoginPassword` / 高熵登录密钥）**：仅用于向服务端认证管理会话，服务端使用独立随机盐进行 Argon2id 哈希存储；**与 Vault 加密主密码完全无关**。
2. **Vault 主密码（`VaultPassphrase`）**：强制高熵校验（推荐系统生成 6~8 词随机短语），仅留在浏览器内存，经 Argon2id 派生 `MasterKEK`，用于解包 `Owner_Vault_KEK`。
   - **诚实声明**：离线数据库泄露后，攻击者仍可对 `WrappedVaultKEK_Master` 发起针对 `VaultPassphrase` 的离线暴力破解，因此主密码必须具备高熵，绝不可使用短口令。

### 2.2 恢复码双路径派生（修复 `/auth/recover` 零知识边界）

初始化时浏览器 CSPRNG 生成 256-bit `RecoveryCode`（格式为带校验码的分组字符，打印离线保存），前端通过 HKDF 派生出互不可逆的两个子密钥：

```text
RecoveryCode (256-bit CSPRNG，绝不离开浏览器)
├─ RecoveryAuthKey = HKDF-SHA256(ikm=RecoveryCode, salt="afterglow-rec-v1", info="recovery-auth-v1", len=32)
│   └── 仅发送给服务端校验恢复身份（服务端再做 Argon2id 哈希存储）
└─ RecoveryKEK     = HKDF-SHA256(ikm=RecoveryCode, salt="afterglow-rec-v1", info="recovery-kek-v1", len=32)
    └── 仅留在浏览器本地解开 WrappedVaultKEK_Recovery
```

执行自助恢复时，前端先发 `RecoveryAuthKey` 获取 `WrappedVaultKEK_Recovery`（或在本地离线恢复），本地解包出 `Owner_Vault_KEK` 后重新用新主密码包裹并上传；**原始 `RecoveryCode` 与 `RecoveryKEK` 永远不出现在任何网络请求中**。

### 2.3 Owner 身份签名密钥对与 Per-Item DEK 多路径信封

初始化时浏览器同时生成 Owner 专属 **Ed25519 身份密钥对 `(OwnerSignPriv, OwnerSignPub)`**：
- `OwnerSignPriv` 使用 `Owner_Vault_KEK` 加密为 `WrappedSignPriv_Owner` 存库，仅 Owner 解锁 Vault 后在浏览器内存解开用于签发交付包；
- `OwnerSignPub` 公开存储在服务端，**并明文印在每张接收人纸质应急卡上（连同 8 字节短指纹）**。

每条 Vault 条目采用独立 `DEK` 信封结构：

```text
随机生成 256-bit DEK_i（每次创建、编辑正文或撤销重加密均全新 CSPRNG 生成）
│
├── 正文加密：AES-256-GCM(key=DEK_i, nonce=random_96bit, aad=len_prefix(schema, item_id, item_version, "payload"))
│
├── WrappedDEK_Owner：AES-256-GCM(key=Owner_Vault_KEK, nonce=random_96bit, aad=len_prefix(item_id, item_version, "owner"), pt=DEK_i)
│
├── WrappedDEK_Recipient_j（S1 接收人领取路径，MVP 核心）：
│   ├── ClaimEncKey_j = HKDF-SHA256(ikm=ClaimKey_j, salt="afterglow-claim-v1", info="dek-wrap-v1", len=32)
│   ├── ClaimKeyID_j  = Hex(SHA-256("afterglow-claim-id-v1" || ClaimKey_j)[0:8])   // 仅用于纸卡核对
│   └── WrappedDEK_Recipient_j = AES-256-GCM(key=ClaimEncKey_j, nonce=random_96bit, aad=len_prefix(item_id, item_version, recipient_id, ClaimKeyID_j), pt=DEK_i)
│       （同时为便于同一接收人复用纸卡，Owner 可选将 ClaimKey_j 用 Owner_Vault_KEK 加密为 WrappedClaimKey_Owner 托管）
│
└── BundleManifest Signature（MVP 必选防伪造）：
    └── OwnerSig = Ed25519.Sign(OwnerSignPriv, "afterglow-bundle-sig-v1" || CanonicalJSON(BundleManifest))
```

---

## 3. 接收人纸质应急卡与防错输入设计（易用性与安全性兼顾）

256-bit 随机 `ClaimKey` 不适合普通家人纯手抄，纸质应急卡必须同时提供 **QR 码 + 防错编码文本**：

1. **扫码优先**：卡片印制高容错（Level M）QR 码，离线解密器支持拍照/上传图片或手动输入；
2. **人工防错编码（Crockford Base32 + CRC-16/CCITT-FALSE）**：对 `ASCII(UPPER(prefix) + ":") || 32-byte Key` 计算 **CRC-16/CCITT-FALSE**（poly `0x1021`、init `0xFFFF`、无输入/输出反射、xorout `0x0000`），将 32 字节密钥与 2 字节大端 CRC 拼接为 34 字节（272 bits），按 MSB-first 编码为不含易混淆字符（`I/L/O/U`）的 **55 位字符（末尾 3 bits 强制补 0，解码端拒绝非零填充位）**，按 5 位一组用短横线分隔（例如 `AGCK1-7K9M2-4P8QX-...`）。只要输入错任意 1~2 个字符，离线解密页立即离线高亮提示“卡片字符核对有误”，不依赖服务端报错；
3. **卡片同印信息**：`OwnerSignPub`（或指纹校验串）、`ClaimKeyID_j`（帮助区分多张卡片）、离线解密器可信副本核对提示与「给家属的第一页纸」操作指引。

---

## 4. 版本、轮换与撤销真值表（可测试规范）

为了彻底消除版本与撤销边界歧义，以下规则将直接转化为 Phase 1 自动化测试用例：

| 场景 | 旧卡能否解开**旧**密文包？ | 新卡能否解开**旧**密文包？ | 旧卡能否解开**新**密文包？ | 必须执行的系统副作用 |
| :--- | :---: | :---: | :---: | :--- |
| **编辑条目正文（未换卡）** | 能（若旧包已被保存） | —（未换卡） | 能（复用同 `ClaimKey`，但新包用全新 `DEK_new` 与 `item_version+1`） | 作废服务端旧版本密文；同步更新冗余应急包镜像 |
| **接收人卡片遗失 / 主动轮换卡片** | 能（已外泄的历史密文包物理上无法收回） | **不能**（新旧 `ClaimKey` 不同） | **不能**（已用全新 `DEK_new` 与新 `ClaimKey_new` 重加密） | 为该接收人所有有效条目生成全新 `DEK_new` 并重签 Manifest；**取消所有未发送的旧版本 Outbox 待投递任务**；更新冗余应急包镜像 |
| **撤销多接收人条目中的某一位接收人 R_A** | 若 R_A 生前已拿到旧密文包则无法物理收回 | 其余接收人（R_B）无需换卡，仍可解开新版本密文包 | **不能**（R_A 被移出 `grants`，且条目整体使用全新 `DEK_new` 重加密） | 原子事务内同时重加密条目正文、为剩余合法接收人重新包裹 `DEK_new` 并递增 `item_version`，防止部分版本不一致 |
| **更换 Owner 主密码** | 不受影响 | 不受影响 | 不受影响 | 仅重新包裹 `Owner_Vault_KEK`，无需重加密条目与纸卡 |

---

## 5. 自包含离线解密包与防邮件拦截规范（Offline Bundle `v1`）

### 5.1 交付载体策略（规避邮件过滤与前端投毒）

- **痛点**：主流邮件服务商（Gmail、QQ、企业邮箱）常拦截 `.html` 附件，且单封邮件附件通常限制在 10~25 MB；此外若主节点已被 root 篡改，从主节点随信发出的 `.html` 本身可能带毒。
- **v1.1 规范解法**：
  1. **年度彩排预置可信解密器**：在每年彩排时，接收人从可信发布渠道（或 Owner 亲自拷贝/验证过 SHA-256 哈希）在自己电脑/U 盘留存一份离线 `afterglow-decrypt.html` 可信副本；
  2. **正式交付默认发送纯数据密文包（`.agbundle.json`）**：体积小、不易被邮箱当作恶意脚本拦截；超大附件支持按分卷（如每卷 8 MB）拆分并附带总 Manifest 校验；
  3. **强来源验签**：离线解密器打开 `.agbundle.json` 后，**第一步必须用纸质应急卡上的 `OwnerSignPub` 验证 `owner_signature_b64url`**。若签名验证失败，界面红色警报阻止阅读，直接识破被入侵服务器伪造的假遗书！

### 5.2 `.agbundle.json` 规范结构

```json
{
  "manifest": {
    "schema_version": "afterglow.bundle.v1",
    "crypto_suite": "ag-v1",
    "bundle_id": "uuid",
    "release_id": "uuid-or-drill-id",
    "is_drill": false,
    "item_id": "uuid",
    "item_version": 3,
    "created_at": "2026-12-22T15:00:00Z",
    "owner_sign_pub_b64url": "...",
    "recipient_id": "uuid",
    "recipient_label": "给家人",
    "wrapped_dek": {
      "mode": "claim_key_v1",
      "claim_key_id": "a1b2c3d4e5f60708",
      "nonce_b64url": "...",
      "ciphertext_b64url": "..."
    },
    "payload": {
      "nonce_b64url": "...",
      "ciphertext_b64url": "...",
      "aad_b64url": "...",
      "ciphertext_sha256_b64url": "..."
    }
  },
  "owner_signature_b64url": "..."
}
```

---

## 6. 后端校验边界与 Phase 2 Shamir 诚实声明

1. **后端结构校验声明**：后端 API 仅定义密文字段并严格校验 Base64URL 编码、nonce 长度（12 字节）、SHA-256 一致性、版本号递增以及 `Ed25519` 签名合法性。**服务端客观上无法证明任意密文字节流在客户端一定经过了正确加密**，正文机密性由客户端密码学实现与单元测试保障。
2. **Phase 2 Shamir 边界声明**：
   - 服务端托管分片明确定义为**策略托管分片（Policy-Escrowed Share）**，而非无信任密码学时间锁；
   - 分片校验清单明确命名为**分片完整性承诺（Share Integrity Commitment）**，用于检测输入错误或单分片被篡改；
   - 强制校验**禁止合谋约束**：任何 S2 条目在前端生成分片时，系统校验“服务端托管分片数 + 全部受益人持有分片数 < 阈值 M”，确保即使主节点与全部受益人合谋仍无法绕过独立非受益见证人。
