import {
  afterEach,
  beforeEach,
  describe,
  expect,
  test,
  rs,
} from "@rstest/core";

const ENV_KEYS = [
  "NODE_ENV",
  "MAIA_INTERNAL_GATEWAY_BASE_URL",
] as const;

type EnvSnapshot = Partial<
  Record<(typeof ENV_KEYS)[number], string | undefined>
>;

function snapshotEnv(): EnvSnapshot {
  const snapshot: EnvSnapshot = {};
  for (const key of ENV_KEYS) {
    snapshot[key] = process.env[key];
  }
  return snapshot;
}

function setEnv(key: (typeof ENV_KEYS)[number], value: string | undefined) {
  const env = process.env as Record<string, string | undefined>;
  if (value === undefined) {
    delete env[key];
  } else {
    env[key] = value;
  }
}

function restoreEnv(snapshot: EnvSnapshot) {
  for (const key of ENV_KEYS) {
    setEnv(key, snapshot[key]);
  }
}

async function loadFreshConfig() {
  rs.resetModules();
  return await import("@/core/auth/gateway-config");
}

describe("getGatewayConfig", () => {
  let saved: EnvSnapshot;

  beforeEach(() => {
    saved = snapshotEnv();
    setEnv("MAIA_INTERNAL_GATEWAY_BASE_URL", undefined);
  });

  afterEach(() => {
    restoreEnv(saved);
  });

  test("returns localhost default when env is unset in development", async () => {
    setEnv("NODE_ENV", "development");

    const { getGatewayConfig } = await loadFreshConfig();
    const cfg = getGatewayConfig();

    expect(cfg.internalGatewayUrl).toBe("http://127.0.0.1:8002");
  });

  test("returns localhost default when env is unset in production (regression: issue #2705)", async () => {
    setEnv("NODE_ENV", "production");

    const { getGatewayConfig } = await loadFreshConfig();

    expect(() => getGatewayConfig()).not.toThrow();
    const cfg = getGatewayConfig();
    expect(cfg.internalGatewayUrl).toBe("http://127.0.0.1:8002");
  });

  test("uses env value verbatim when set, regardless of NODE_ENV", async () => {
    setEnv("NODE_ENV", "production");
    setEnv("MAIA_INTERNAL_GATEWAY_BASE_URL", "https://gw.example.com/");

    const { getGatewayConfig } = await loadFreshConfig();
    const cfg = getGatewayConfig();

    expect(cfg.internalGatewayUrl).toBe("https://gw.example.com");
  });
});
