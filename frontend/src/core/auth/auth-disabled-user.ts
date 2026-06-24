import type { User } from "./types";

export const AUTH_DISABLED_USER: User = {
  id: "default",
  email: "default@test.local",
  system_role: "admin",
  name: "Default User",
  avatar: "",
  needs_setup: false,
  oauth_provider: null,
};
