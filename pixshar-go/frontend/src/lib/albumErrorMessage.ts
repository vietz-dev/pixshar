import type { useTranslations } from "use-intl";

const fields = ["name", "slug", "description", "password"] as const;

type TranslateAlbumFields = ReturnType<typeof useTranslations<"admin.albumFields">>;

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object";
}

export async function albumErrorMessage(
  response: Response,
  fallback: string,
  t: TranslateAlbumFields,
): Promise<string> {
  // A conflict on an album can only be its share link.
  if (response.status === 409) return t("slugTaken");
  const data: unknown = await response.json().catch(() => null);
  if (!isRecord(data)) return fallback;
  const { error } = data;
  if (error === "Album has expired") return t("expired");
  if (!isRecord(error) || error.name !== "ZodError" || !Array.isArray(error.issues)) {
    return fallback;
  }

  const issues: unknown[] = error.issues;
  for (const issue of issues) {
    if (!isRecord(issue)) continue;
    const { path } = issue;
    if (!Array.isArray(path)) continue;
    const field = fields.find((field) => field === path[0]);
    if (!field) continue;

    if (issue.code === "too_big" && typeof issue.maximum === "number") {
      return t("tooLong", { field: t(field), maximum: issue.maximum });
    }
    if (
      field !== "description" &&
      ((issue.code === "too_small" && issue.minimum === 1) ||
        (issue.code === "invalid_type" && issue.received === "undefined"))
    ) {
      return t(`required.${field}`);
    }
    if (field === "slug" && issue.code === "invalid_string") return t("required.slug");
    return t("invalid", { field: t(field) });
  }
  return fallback;
}
