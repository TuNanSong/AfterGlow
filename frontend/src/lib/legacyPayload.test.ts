import { describe, expect, it } from "vitest";
import {
  buildPasskeyVaultKEKAAD,
  derivePasskeyKEK,
  equalBytes,
  randomBytes,
  unwrapKeyWithKEK,
  wrapKeyWithKEK,
} from "../crypto";
import {
  createDefaultLegacyPayload,
  LEGACY_PAYLOAD_SCHEMA_V1,
  parseLegacyPayload,
  serializeLegacyPayload,
  validateLegacyPayloadForSave,
} from "./legacyPayload";

describe("Passkey PRF Vault KEK wrapping", () => {
  it("derives deterministic Passkey KEK and round-trips Owner_Vault_KEK with credential-bound AAD", async () => {
    const prfOutput = randomBytes(32);
    const prfSalt = randomBytes(32);
    const vaultKEK = randomBytes(32);
    const credID = "macbook-touchid-cred-test-001";

    const kek1 = await derivePasskeyKEK(prfOutput, prfSalt);
    const kek2 = await derivePasskeyKEK(prfOutput, prfSalt);
    expect(equalBytes(kek1, kek2)).toBe(true);

    const aad = buildPasskeyVaultKEKAAD(credID);
    const wrapped = await wrapKeyWithKEK(kek1, vaultKEK, aad);
    const unwrapped = await unwrapKeyWithKEK(kek2, wrapped, aad);
    expect(equalBytes(unwrapped, vaultKEK)).toBe(true);

    // Wrong credential ID must fail AEAD authentication
    await expect(unwrapKeyWithKEK(kek2, wrapped, buildPasskeyVaultKEKAAD("other-cred"))).rejects.toThrow();
  });
});

describe("afterglow.legacy_payload.v1 helpers", () => {
  it("forces HIGH_SECRET_NO_CLOUD_LLM for all non-memories_media categories and round-trips cleanly", () => {
    const draft = createDefaultLegacyPayload("asset_finance", "主卡与理财");
    draft.sensitivity = "STANDARD"; // Attempt downgrade
    draft.sensitive_fields = {
      bank_accounts: [
        { institution: "招商银行", last4: "8842", location_note: "卧室抽屉红色卡包", secret_hint: "生日后六位" },
        { institution: "", last4: "", location_note: "", secret_hint: "" },
      ],
    };

    const jsonStr = serializeLegacyPayload(draft, "主卡与理财总览", "asset_finance");
    const parsed = parseLegacyPayload(jsonStr);
    expect(parsed).not.toBeNull();
    expect(parsed?.schema).toBe(LEGACY_PAYLOAD_SCHEMA_V1);
    expect(parsed?.sensitivity).toBe("HIGH_SECRET_NO_CLOUD_LLM");
    expect(parsed?.sensitive_fields?.bank_accounts).toHaveLength(1);
    expect(parsed?.sensitive_fields?.bank_accounts?.[0].last4).toBe("8842");

    // membership_accounts must also enforce Default-Deny high-secret alignment with backend IsHighSecretForExternalLLM
    const membership = createDefaultLegacyPayload("membership_accounts", "会员退订");
    membership.sensitivity = "STANDARD";
    const parsedMembership = parseLegacyPayload(serializeLegacyPayload(membership, "会员退订", "membership_accounts"));
    expect(parsedMembership?.sensitivity).toBe("HIGH_SECRET_NO_CLOUD_LLM");
  });

  it("rejects dangerous root paths for local_cleanup", () => {
    const cleanup = createDefaultLegacyPayload("cleanup_directive", "清理桌面");
    cleanup.actions = [
      { id: "c1", kind: "local_cleanup", params: { target_path: "~/" } },
    ];
    expect(validateLegacyPayloadForSave(cleanup)).toContain("拒绝危险路径");

    cleanup.actions = [
      { id: "c1", kind: "local_cleanup", params: { target_path: "~/Desktop/PrivateTemp" } },
    ];
    expect(validateLegacyPayloadForSave(cleanup)).toBe("");
  });

  it("returns null for plain prose letters", () => {
    expect(parseLegacyPayload("亲爱的家人，这是一封普通文本信件。")).toBeNull();
  });

  it("enforces Default-Deny isolation and preserves priority for agent_cli_task", () => {
    const media = createDefaultLegacyPayload("memories_media", "公开创作整理");
    media.actions = [
      {
        id: "act-cli-1",
        kind: "agent_cli_task",
        priority: 25,
        description: "生成索引",
        params: { instruction: "整理公开博客草稿索引", cli_preset: "codex-safe" },
      },
    ];
    expect(validateLegacyPayloadForSave(media)).toBe("");

    const serialized = serializeLegacyPayload(media, "公开创作整理", "memories_media");
    const parsed = parseLegacyPayload(serialized);
    expect(parsed?.actions?.[0].priority).toBe(25);
    expect(parsed?.actions?.[0].params?.cli_preset).toBe("codex-safe");

    // Empty instruction must be rejected
    media.actions[0].params = { instruction: "   " };
    expect(validateLegacyPayloadForSave(media)).toContain("必须填写精简执行指令");

    // High-secret sensitivity or non-memories_media category must be blocked
    media.actions[0].params = { instruction: "整理目录" };
    media.sensitivity = "HIGH_SECRET_NO_CLOUD_LLM";
    expect(validateLegacyPayloadForSave(media)).toContain("默认硬隔离");

    media.sensitivity = "STANDARD";
    expect(validateLegacyPayloadForSave(media, "asset_finance")).toContain("默认硬隔离");
    expect(validateLegacyPayloadForSave(media, "membership_accounts")).toContain("默认硬隔离");
  });
});
