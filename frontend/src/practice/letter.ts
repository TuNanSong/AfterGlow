import {
  computePublicKeyFingerprint, createSignedBundle, decodeBase64URL,
  decodeClaimPaperKey, decryptSignedBundle, encodeBase64URL, encodeClaimPaperKey,
  generateOwnerSignKeyPair, randomBytes, randomUUID, utf8Decode,
} from "../crypto";
import type { SignedBundle } from "../crypto";

export const phrases = ["橘子汽水", "桂花糖", "薄荷冰"] as const;

export interface SampleLetter {
  bundle: SignedBundle;
  paperKey: string;
  ownerPublic: string;
  fingerprint: string;
}

// Intentionally takes no user input. Never load a profile, grant, or address here.
export async function makeLetter(): Promise<SampleLetter> {
  const owner = await generateOwnerSignKeyPair();
  const key = randomBytes(32);
  try {
    const phrase = phrases[randomBytes(1)[0] % phrases.length];
    const { signedBundle } = await createSignedBundle({
      bundleID: randomUUID(), itemID: randomUUID(), releaseID: randomUUID(),
      isDrill: true, itemVersion: 1, createdAt: new Date(),
      recipientID: "sample-family", recipientLabel: "家人（练习）",
      ownerSeed: owner.seed, ownerSignPublicKey: owner.publicKey, claimKey: key,
      plaintext: [
        "小满，",
        "你上次问起外婆年轻时的照片。我把底片都扫好了，存在书房第二个抽屉里那块蓝色硬盘上。",
        "先看「夏天」那一夹。穿白衬衫、站在自行车旁边笑的，就是她。",
        "这回的暗号是「" + phrase + "」。",
      ].join("\n\n"),
    });
    return {
      bundle: signedBundle, paperKey: encodeClaimPaperKey(key),
      ownerPublic: encodeBase64URL(owner.publicKey),
      fingerprint: await computePublicKeyFingerprint(owner.publicKey),
    };
  } finally {
    key.fill(0);
    owner.seed.fill(0);
  }
}

export async function openLetter(letter: SampleLetter) {
  if (letter.bundle.manifest.is_drill !== true) throw new Error("此页面仅供样信体验");
  const key = decodeClaimPaperKey(letter.paperKey);
  try {
    const plain = await decryptSignedBundle(decodeBase64URL(letter.ownerPublic), key, letter.bundle);
    try {
      const message = utf8Decode(plain);
      const phrase = phrases.find(p => message.includes("「" + p + "」"));
      if (!phrase) throw new Error("缺少样信暗号");
      return { message, phrase };
    } finally {
      plain.fill(0);
    }
  } finally {
    key.fill(0);
  }
}
