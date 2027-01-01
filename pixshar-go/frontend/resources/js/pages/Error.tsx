import { Box, Heading, Link, Text } from "@chakra-ui/react";
import { Head } from "@inertiajs/react";
import { useTranslations } from "use-intl";

export default function Error({ status }: { status: number }) {
  const t = useTranslations("common.errorPage");
  const title = status === 404 ? t("notFound") : t("failed");

  return (
    <Box as="main" mx="auto" maxW="xl" py="16" px="6">
      <Head title={title} />
      <Heading>{title}</Heading>
      <Text my="4">Pixshar · HTTP {status}</Text>
      <Link href="/">{t("home")}</Link>
    </Box>
  );
}
