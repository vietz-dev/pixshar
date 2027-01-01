import type { useTranslations } from "use-intl";
import { retryAfterSeconds } from "./retryAfter";

type TranslateAuthErrors = ReturnType<typeof useTranslations<"auth.errors">>;

/** Turns a refused sign-in request into text in the page's language; the API answers in English. */
export async function authError(
  response: Response,
  fallback: string,
  t: TranslateAuthErrors,
): Promise<{ code?: string; message: string }> {
  if (response.status === 429) {
    return { message: t("tooManyAttempts", { seconds: retryAfterSeconds(response) }) };
  }
  const { code } = (await response.json().catch(() => ({}))) as { code?: string };
  switch (code) {
    case "INVALID_EMAIL_OR_PASSWORD":
      return { code, message: t("invalidCredentials") };
    case "EMAIL_NOT_VERIFIED":
      return { code, message: t("emailNotVerified") };
    case "INVALID_EMAIL":
      return { code, message: t("invalidEmail") };
    case "PASSWORD_TOO_SHORT":
      return { code, message: t("passwordTooShort") };
    case "PASSWORD_TOO_LONG":
      return { code, message: t("passwordTooLong") };
    default:
      return { code, message: fallback };
  }
}
