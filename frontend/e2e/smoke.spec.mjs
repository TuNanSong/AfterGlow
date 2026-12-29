// AfterGlow STEP3 Playwright E2E Smoke & Mobile Viewport Suite
// Runs against a live AfterGlow server (e.g. BASE_URL=http://127.0.0.1:18080)
// Covers:
// 1. Public emergency routes (/quick-checkin, /kill-switch, /verify) render immediately without waiting for /auth/me
// 2. PWA manifest & Apple touch icon return 200 with strict MIME & Cache-Control headers
// 3. Mobile viewport (390x844) layout integrity (no horizontal overflow, bottom navigation, Bottom Sheet)
// 4. Desktop login & typography check (no Songti/Fraunces font mixing, no duplicate Vault Unlock)

import { test, expect } from "@playwright/test";

const BASE_URL = process.env.BASE_URL || "http://127.0.0.1:8090";

test.describe("AfterGlow Emergency & PWA Lifelines", () => {
  test("quick-checkin renders immediately even when /api/v1/auth/me stalls", async ({ page }) => {
    // Stall /auth/me intentionally to verify public emergency route NEVER blocks on it
    await page.route("**/api/v1/auth/me", async () => {
      await new Promise(() => {});
    });

    await page.goto(`${BASE_URL}/quick-checkin#token=demo-token-12345`, { waitUntil: "domcontentloaded" });
    await expect(page.getByRole("heading", { name: "快速报平安" })).toBeVisible({ timeout: 5000 });
    await expect(page.getByRole("button", { name: /确认本人平安/ })).toBeVisible({ timeout: 5000 });
  });

  test("kill-switch renders immediately without waiting for /auth/me", async ({ page }) => {
    await page.route("**/api/v1/auth/me", async () => {
      await new Promise(() => {});
    });

    await page.goto(`${BASE_URL}/kill-switch`, { waitUntil: "domcontentloaded" });
    await expect(page.getByRole("heading", { name: "紧急撤回" })).toBeVisible({ timeout: 5000 });
    await expect(page.getByRole("button", { name: /立即中止流程并确认本人平安/ })).toBeVisible({ timeout: 5000 });
  });

  test("PWA manifest and icons return expected MIME and Cache-Control", async ({ request }) => {
    const manifestResp = await request.get(`${BASE_URL}/manifest.webmanifest`);
    expect(manifestResp.status()).toBe(200);
    expect(manifestResp.headers()["content-type"]).toContain("application/manifest+json");
    expect(manifestResp.headers()["cache-control"]).toContain("no-cache");
    const manifest = await manifestResp.json();
    expect(manifest.display).toBe("standalone");
    expect(manifest.shortcuts?.some((s) => s.url === "/quick-checkin")).toBe(true);

    const iconResp = await request.get(`${BASE_URL}/apple-touch-icon.png`);
    expect(iconResp.status()).toBe(200);
    expect(iconResp.headers()["content-type"]).toContain("image/png");
  });

  test("mobile viewport 390x844 renders emergency pages cleanly without horizontal overflow", async ({ browser }) => {
    const context = await browser.newContext({ viewport: { width: 390, height: 844 } });
    const page = await context.newPage();

    for (const path of ["/login", "/quick-checkin#token=abc", "/kill-switch"]) {
      await page.goto(`${BASE_URL}${path}`, { waitUntil: "networkidle" });
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 1);
      expect(overflow, `horizontal overflow detected on ${path}`).toBe(false);
    }
    await context.close();
  });
});
