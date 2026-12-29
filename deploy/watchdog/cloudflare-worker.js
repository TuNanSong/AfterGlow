/**
 * AfterGlow Independent Anti-Rollback Edge Watchdog (Cloudflare Workers + KV)
 *
 * Implements the exact AfterGlow HTTPAnchorClient contract:
 *   - POST /checkpoint        (Authorization: Bearer <ANCHOR_SECRET>)
 *   - GET  /checkpoint/latest (Authorization: Bearer <ANCHOR_SECRET>)
 *
 * Security invariants enforced by this independent node:
 *   1. Constant-time Bearer token check (ANCHOR_SECRET Worker secret)
 *   2. Monotonicity enforcement: rejects any rollback of instance_id, state_epoch,
 *      audit_seq, or emergency_bundle_revision, and rejects hash forks at equal seq.
 *   3. Returns exact AnchorPeerState fields accepted by Go DisallowUnknownFields().
 */

const KV_KEY = "afterglow:checkpoint:latest";

function timingSafeEqual(a, b) {
  if (typeof a !== "string" || typeof b !== "string") return false;
  const enc = new TextEncoder();
  const ab = enc.encode(a);
  const bb = enc.encode(b);
  const len = Math.max(ab.byteLength, bb.byteLength, 64);
  const pa = new Uint8Array(len);
  const pb = new Uint8Array(len);
  pa.set(ab);
  pb.set(bb);
  let diff = ab.byteLength ^ bb.byteLength;
  for (let i = 0; i < len; i++) diff |= pa[i] ^ pb[i];
  return diff === 0;
}

function json(body, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: {
      "content-type": "application/json; charset=utf-8",
      "cache-control": "no-store",
    },
  });
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    if (request.method === "GET" && url.pathname === "/healthz") {
      return json({ ok: true, service: "afterglow-edge-watchdog" });
    }

    const expectedSecret = (env.ANCHOR_SECRET || "").trim();
    if (!expectedSecret) {
      return json({ error: "ANCHOR_SECRET not configured" }, 503);
    }
    const auth = request.headers.get("authorization") || "";
    const token = auth.startsWith("Bearer ") ? auth.slice(7).trim() : "";

    if (request.method === "POST" && url.pathname === "/admin/reset") {
      const adminSecret = (env.ADMIN_SECRET || "").trim();
      if (!adminSecret || !timingSafeEqual(token, adminSecret)) {
        return json({ error: "unauthorized" }, 401);
      }
      await env.AFTERGLOW_ANCHOR_KV.delete(KV_KEY);
      return json({ ok: true, reset: true });
    }

    if (!timingSafeEqual(token, expectedSecret)) {
      return json({ error: "unauthorized" }, 401);
    }

    if (request.method === "GET" && url.pathname === "/checkpoint/latest") {
      const raw = await env.AFTERGLOW_ANCHOR_KV.get(KV_KEY);
      if (!raw) return json({ error: "not_found" }, 404);
      return new Response(raw, {
        status: 200,
        headers: {
          "content-type": "application/json; charset=utf-8",
          "cache-control": "no-store",
        },
      });
    }

    if (request.method === "POST" && url.pathname === "/checkpoint") {
      let cp;
      try {
        cp = await request.json();
      } catch {
        return json({ error: "invalid_json" }, 400);
      }
      if (
        !cp ||
        typeof cp.instance_id !== "string" ||
        !cp.instance_id ||
        !Number.isInteger(cp.state_epoch) ||
        !Number.isInteger(cp.audit_seq) ||
        !Number.isInteger(cp.emergency_bundle_revision) ||
        typeof cp.chain_head_hash_b64url !== "string"
      ) {
        return json({ error: "invalid_checkpoint" }, 400);
      }

      const prevRaw = await env.AFTERGLOW_ANCHOR_KV.get(KV_KEY);
      if (prevRaw) {
        const prev = JSON.parse(prevRaw);
        if (prev.instance_id !== cp.instance_id) {
          return json({ error: "instance_id_mismatch" }, 409);
        }
        if (
          cp.state_epoch < prev.state_epoch ||
          cp.audit_seq < prev.audit_seq ||
          cp.emergency_bundle_revision < prev.emergency_bundle_revision
        ) {
          return json({ error: "rollback_detected" }, 409);
        }
        if (
          cp.state_epoch === prev.state_epoch &&
          cp.audit_seq === prev.audit_seq &&
          prev.chain_head_hash_b64url &&
          cp.chain_head_hash_b64url !== prev.chain_head_hash_b64url
        ) {
          return json({ error: "audit_chain_fork_detected" }, 409);
        }
      }

      const stored = {
        peer_id: env.PEER_ID || "cf-edge-watchdog-1",
        instance_id: cp.instance_id,
        state_epoch: cp.state_epoch,
        audit_seq: cp.audit_seq,
        chain_head_hash_b64url: cp.chain_head_hash_b64url,
        emergency_bundle_revision: cp.emergency_bundle_revision,
      };
      await env.AFTERGLOW_ANCHOR_KV.put(KV_KEY, JSON.stringify(stored));
      return json({ ok: true, stored });
    }

    return json({ error: "not_found" }, 404);
  },
};
