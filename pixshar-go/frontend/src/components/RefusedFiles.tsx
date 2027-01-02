import { Alert, Box } from "@chakra-ui/react";
import { useTranslations } from "next-intl";
import { fileRefusal, type FileRefusal } from "../lib/uploadClient";
import { randomTint, type UploadItem } from "./UploadTray";

export interface RefusedFile {
  name: string;
  reason: FileRefusal;
}

const NAMES_SHOWN = 3;

/** Splits a selection into upload items, whose files go into `files`, and what cannot be uploaded. */
export function selectFiles(selection: FileList, files: Map<string, File>) {
  const accepted: UploadItem[] = [];
  const refused: RefusedFile[] = [];
  for (const file of selection) {
    const reason = fileRefusal(file);
    if (reason) {
      refused.push({ name: file.name, reason });
      continue;
    }
    const id = Math.random().toString(36).slice(2);
    files.set(id, file);
    accepted.push({
      id,
      name: file.name,
      size: file.size,
      status: "queued",
      progress: 0,
      tint: randomTint(),
    });
  }
  return { accepted, refused };
}

export default function RefusedFiles({ files }: { files: RefusedFile[] }) {
  const t = useTranslations("upload.refused");
  if (files.length === 0) return null;
  return (
    <Alert.Root status="warning" role="alert" mb="12px" borderRadius="card">
      <Alert.Indicator />
      <Alert.Description display="grid" gap="4px" minW="0" overflowWrap="anywhere">
        {(["type", "size", "empty", "extension"] as const).map((reason) => {
          const names = files.filter((file) => file.reason === reason).map(({ name }) => name);
          return (
            names.length > 0 && (
              <Box key={reason}>
                {t(reason, {
                  names: names.slice(0, NAMES_SHOWN).join(", "),
                  more: Math.max(0, names.length - NAMES_SHOWN),
                })}
              </Box>
            )
          );
        })}
      </Alert.Description>
    </Alert.Root>
  );
}
