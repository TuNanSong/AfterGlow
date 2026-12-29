import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { useLocation } from "react-router-dom";
import { api, ApiError, setCSRFToken } from "../lib/api";
import type { AuthProfile, BootstrapStatus } from "../types";

export const PUBLIC_EMERGENCY_PATHS = new Set(["/quick-checkin", "/kill-switch", "/verify", "/recover"]);

export function isPublicEmergencyPath(pathname: string): boolean {
  return PUBLIC_EMERGENCY_PATHS.has(pathname);
}

export interface UnlockedVault {
  kek: Uint8Array;
  ownerSeed: Uint8Array;
  ownerPublicKey: Uint8Array;
}

interface AuthContextValue {
  profile: AuthProfile | null;
  bootstrap: BootstrapStatus | null;
  loading: boolean;
  vault: UnlockedVault | null;
  login: (email: string, password: string, rememberDevice?: boolean) => Promise<void>;
  loginWithPasskey: (rememberDevice?: boolean) => Promise<{ vaultUnlocked: boolean }>;
  logout: () => Promise<void>;
  unlock: (passphrase: string) => Promise<void>;
  unlockWithPasskey: () => Promise<void>;
  lock: () => void;
  refreshProfile: () => Promise<void>;
  refreshBootstrap: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const location = useLocation();
  const isEmergencyRoute = isPublicEmergencyPath(location.pathname);
  const [profile, setProfile] = useState<AuthProfile | null>(null);
  const [bootstrap, setBootstrap] = useState<BootstrapStatus | null>(null);
  const [vault, setVault] = useState<UnlockedVault | null>(null);
  const vaultRef = useRef<UnlockedVault | null>(null);
  const authInitializedRef = useRef(false);
  const [authInitialized, setAuthInitialized] = useState(false);
  const authGenRef = useRef(0);
  const profileRef = useRef<AuthProfile | null>(null);
  const [loading, setLoading] = useState(() => !isPublicEmergencyPath(window.location.pathname));

  const refreshBootstrap = useCallback(async () => {
    setBootstrap(await api<BootstrapStatus>("/api/v1/system/bootstrap", { timeoutMs: 8000 }));
  }, []);

  const applyProfile = useCallback((next: AuthProfile) => {
    profileRef.current = next;
    setCSRFToken(next.csrf_token);
    setProfile(next);
  }, []);

  const refreshProfile = useCallback(async () => {
    applyProfile(await api<AuthProfile>("/api/v1/auth/me", { timeoutMs: 10000 }));
  }, [applyProfile]);

  useEffect(() => {
    let active = true;
    // Public emergency routes (/quick-checkin, /kill-switch, /verify, /recover) NEVER block on /auth/me!
    if (isEmergencyRoute) {
      setLoading(false);
      // Lightweight, non-blocking bootstrap probe (e.g., to progressively reveal Passkey check-in button)
      if (!bootstrap) {
        api<BootstrapStatus>("/api/v1/system/bootstrap", { timeoutMs: 6000 })
          .then((boot) => { if (active) setBootstrap(boot); })
          .catch(() => undefined);
      }
      return () => { active = false; };
    }

    if (authInitializedRef.current) {
      setLoading(false);
      return () => { active = false; };
    }

    setLoading(true);
    Promise.allSettled([
      api<BootstrapStatus>("/api/v1/system/bootstrap", { timeoutMs: 10000 }),
      api<AuthProfile>("/api/v1/auth/me", { timeoutMs: 10000 }),
    ])
      .then(([bootResult, meResult]) => {
        if (!active) return;
        authInitializedRef.current = true;
        setAuthInitialized(true);
        if (bootResult.status === "fulfilled") setBootstrap(bootResult.value);
        if (meResult.status === "fulfilled") applyProfile(meResult.value);
      })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [isEmergencyRoute, bootstrap, applyProfile]);

  const clearVault = useCallback(() => {
    authGenRef.current += 1;
    const current = vaultRef.current;
    if (current) {
      current.kek.fill(0);
      current.ownerSeed.fill(0);
      vaultRef.current = null;
    }
    try {
      sessionStorage.removeItem("afterglow:vault-draft:v1");
    } catch {
      // ignore storage errors
    }
    setVault(null);
  }, []);

  const setUnlockedVault = useCallback((nextVault: UnlockedVault) => {
    const prev = vaultRef.current;
    if (prev && prev !== nextVault) {
      prev.kek.fill(0);
      prev.ownerSeed.fill(0);
    }
    vaultRef.current = nextVault;
    setVault(nextVault);
  }, []);

  useEffect(() => {
    const expire = () => {
      authGenRef.current += 1;
      profileRef.current = null;
      setProfile(null);
      clearVault();
      setCSRFToken("");
    };
    window.addEventListener("afterglow:session-expired", expire);
    return () => window.removeEventListener("afterglow:session-expired", expire);
  }, [clearVault]);

  const login = useCallback(async (email: string, password: string, rememberDevice = false) => {
    authGenRef.current += 1;
    const next = await api<AuthProfile>("/api/v1/auth/login", {
      method: "POST",
      timeoutMs: 30000,
      body: JSON.stringify({ email, login_password: password, remember_device: rememberDevice }),
    });
    authInitializedRef.current = true;
    setAuthInitialized(true);
    applyProfile(next);
    clearVault();
  }, [applyProfile, clearVault]);

  const loginWithPasskey = useCallback(async (rememberDevice = false) => {
    const gen = ++authGenRef.current;
    const { loginWithPasskey: runPasskeyLogin } = await import("../lib/webauthn");
    const res = await runPasskeyLogin(rememberDevice);
    if (authGenRef.current !== gen) {
      res.unwrappedVault?.kek.fill(0);
      res.unwrappedVault?.ownerSeed.fill(0);
      return { vaultUnlocked: false };
    }
    authInitializedRef.current = true;
    setAuthInitialized(true);
    applyProfile(res.profile);
    if (res.unwrappedVault) {
      setUnlockedVault(res.unwrappedVault);
      return { vaultUnlocked: true };
    }
    clearVault();
    return { vaultUnlocked: false };
  }, [applyProfile, clearVault, setUnlockedVault]);

  const logout = useCallback(async () => {
    authGenRef.current += 1;
    try {
      if (profileRef.current) await api("/api/v1/auth/logout", { method: "POST" });
    } finally {
      authGenRef.current += 1;
      profileRef.current = null;
      setProfile(null);
      clearVault();
      setCSRFToken("");
    }
  }, [clearVault]);

  const unlock = useCallback(async (passphrase: string) => {
    const currentProfile = profileRef.current;
    if (!currentProfile) throw new Error("请先登录");
    const gen = authGenRef.current;
    const { decodeBase64URL, deriveArgon2idKey, lenPrefix, unwrapKeyWithKEK, utf8 } = await import("../crypto");
    const masterKEK = await deriveArgon2idKey(
      passphrase,
      decodeBase64URL(currentProfile.vault_kdf_salt_b64url),
      currentProfile.vault_kdf_params,
    );
    let kek: Uint8Array | null = null;
    let ownerSeed: Uint8Array | null = null;
    try {
      if (authGenRef.current !== gen || !profileRef.current) {
        throw new Error("登录状态已变更，请重新解锁");
      }
      kek = await unwrapKeyWithKEK(masterKEK, currentProfile.wrapped_vault_kek_master, lenPrefix(utf8("afterglow-vault-kek-v1")));
      ownerSeed = await unwrapKeyWithKEK(kek, currentProfile.wrapped_sign_priv_owner, lenPrefix(utf8("afterglow-sign-priv-v1")));
      if (authGenRef.current !== gen || !profileRef.current) {
        throw new Error("登录状态已变更，请重新解锁");
      }
      const nextVault: UnlockedVault = { kek, ownerSeed, ownerPublicKey: decodeBase64URL(currentProfile.owner_sign_pub_b64url) };
      kek = null; // Ownership transferred to vaultRef
      ownerSeed = null;
      setUnlockedVault(nextVault);
    } finally {
      masterKEK.fill(0);
      kek?.fill(0);
      ownerSeed?.fill(0);
    }
  }, [setUnlockedVault]);

  const unlockWithPasskey = useCallback(async () => {
    if (!profileRef.current) throw new Error("请先登录");
    const gen = authGenRef.current;
    const { loginWithPasskey: runPasskeyLogin } = await import("../lib/webauthn");
    const res = await runPasskeyLogin();
    if (authGenRef.current !== gen || !profileRef.current) {
      res.unwrappedVault?.kek.fill(0);
      res.unwrappedVault?.ownerSeed.fill(0);
      throw new Error("登录状态已变更，请重新登录后解锁");
    }
    if (!res.unwrappedVault) {
      throw new Error("这台设备暂不支持触控ID / 面容ID 直接打开私密信匣，请输入信匣主密码");
    }
    applyProfile(res.profile);
    setUnlockedVault(res.unwrappedVault);
  }, [applyProfile, setUnlockedVault]);

  const lock = useCallback(() => clearVault(), [clearVault]);
  const effectiveLoading = !isEmergencyRoute && (!authInitialized || loading);
  const value = useMemo(
    () => ({
      profile,
      bootstrap,
      loading: effectiveLoading,
      vault,
      login,
      loginWithPasskey,
      logout,
      unlock,
      unlockWithPasskey,
      lock,
      refreshProfile,
      refreshBootstrap,
    }),
    [profile, bootstrap, effectiveLoading, vault, login, loginWithPasskey, logout, unlock, unlockWithPasskey, lock, refreshProfile, refreshBootstrap],
  );
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth() {
  const context = useContext(AuthContext);
  if (!context) throw new Error("useAuth 必须在 AuthProvider 中使用");
  return context;
}

export function isAuthError(reason: unknown) {
  return reason instanceof ApiError && ["UNAUTHORIZED", "SESSION_EXPIRED"].includes(reason.code);
}
