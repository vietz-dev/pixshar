import { Link as InertiaLink, usePage } from "@inertiajs/react";
import { Box, Button, Flex, Heading, Image, Link, SimpleGrid, Stack, Text } from "@chakra-ui/react";
import wedding from "@/assets/demo-wedding.jpg";

type Offer = {
  id: string;
  version: number;
  originalBytes: number;
  termDays: number;
  grossCents: number;
  currency: string;
};

export default function Storefront() {
  const { offers, supportEmail, privacyURL, termsURL, testCheckout } = usePage<{
    offers: Offer[];
    supportEmail: string;
    privacyURL: string;
    termsURL: string;
    testCheckout: boolean;
  }>().props;
  return (
    <Box lang="de" bg="surface" color="fg" minH="100vh">
      <Box as="header" maxW="1200px" mx="auto" px={{ base: 5, md: 10 }} py={6}>
        <Flex align="center" justify="space-between" gap={4} wrap="wrap">
          <Link href="/" fontWeight="700" fontSize="xl" aria-label="Pixshar Startseite">
            pixshar
          </Link>
          <Flex
            as="nav"
            aria-label="Hauptnavigation"
            gap={{ base: 4, md: 8 }}
            align="center"
            wrap="wrap"
          >
            <Link href="#ablauf">So funktioniert’s</Link>
            <Link href="#preise">Preise</Link>
            <Link href="/admin">Mein Album</Link>
          </Flex>
        </Flex>
      </Box>
      <Box as="main">
        <Flex
          maxW="1200px"
          mx="auto"
          px={{ base: 5, md: 10 }}
          pt={{ base: 8, md: 16 }}
          pb={{ base: 12, md: 24 }}
          gap={{ base: 8, md: 16 }}
          align="center"
          direction={{ base: "column", md: "row" }}
        >
          <Stack gap={6} flex="1" align="start">
            <Text fontSize="sm" fontWeight="600">
              Für eure besonderen Momente
            </Text>
            <Heading
              as="h1"
              fontFamily="serif"
              fontWeight="400"
              lineHeight="1.03"
              fontSize={{ base: "4xl", md: "6xl", lg: "7xl" }}
            >
              Erinnerungen teilen. Ganz einfach.
            </Heading>
            <Text fontSize="lg" lineHeight="1.7" maxW="32rem">
              Ob Hochzeit, Geburtstag oder Familienfest: Erstellt euer Album in wenigen Schritten
              und teilt es mit euren Liebsten. Eure Gäste laden ihre Bilder direkt hoch – ganz ohne
              Konto.
            </Text>
            <Flex gap={5} align="center" wrap="wrap">
              <Button asChild colorPalette="accent" size="lg">
                <InertiaLink href="/admin">Mein Album öffnen</InertiaLink>
              </Button>
              <Link href="/demo" textDecoration="underline">
                Demo ansehen
              </Link>
            </Flex>
            <Text fontSize="sm">Neue Buchungen sind noch nicht geöffnet.</Text>
          </Stack>
          <Box flex="1" w="full" maxW="510px">
            <Image
              src={wedding}
              alt="Blumen auf einer gedeckten Hochzeitstafel"
              w="full"
              h={{ base: "360px", md: "570px" }}
              objectFit="cover"
              borderRadius="card"
            />
            <Text fontSize="xs" mt={2}>
              Beispielfoto: Céline Druguet / Unsplash
            </Text>
          </Box>
        </Flex>
        <Box as="section" id="ablauf" bg="bg" py={{ base: 14, md: 24 }} px={{ base: 5, md: 10 }}>
          <Box maxW="1120px" mx="auto">
            <Heading
              as="h2"
              fontFamily="serif"
              fontWeight="400"
              fontSize={{ base: "3xl", md: "5xl" }}
              mb={10}
            >
              Einfach teilen. Gemeinsam erinnern.
            </Heading>
            <SimpleGrid columns={{ base: 1, md: 3 }} gap={10}>
              <Box>
                <Heading as="h3" size="md" mb={3}>
                  1. QR-Code teilen
                </Heading>
                <Text>
                  Erstellt euer Album und teilt den Link oder einen gedruckten QR-Code. Das Passwort
                  gebt ihr separat weiter.
                </Text>
              </Box>
              <Box>
                <Heading as="h3" size="md" mb={3}>
                  2. Bilder hinzufügen
                </Heading>
                <Text>
                  Gäste öffnen das Album auf ihrem Handy und laden Fotos ohne eigenes Konto hoch.
                </Text>
              </Box>
              <Box>
                <Heading as="h3" size="md" mb={3}>
                  3. Erinnerungen sichern
                </Heading>
                <Text>Ihr könnt eure Fotos während der Laufzeit ansehen und herunterladen.</Text>
              </Box>
            </SimpleGrid>
          </Box>
        </Box>
        <Box
          as="section"
          id="preise"
          maxW="1200px"
          mx="auto"
          px={{ base: 5, md: 10 }}
          py={{ base: 14, md: 24 }}
        >
          <Heading
            as="h2"
            fontFamily="serif"
            fontWeight="400"
            fontSize={{ base: "3xl", md: "5xl" }}
          >
            Ein Preis. Eure Zeit.
          </Heading>
          <Text mt={4} mb={8}>
            Einmalzahlung inklusive Mehrwertsteuer. Keine automatische Verlängerung.
          </Text>
          <SimpleGrid columns={{ base: 1, sm: 2, lg: 4 }} gap={4}>
            {offers.map((offer) => (
              <Box
                key={`${offer.id}-${offer.version}`}
                borderWidth="1px"
                borderColor="border"
                borderRadius="card"
                p={6}
              >
                <Heading as="h3" size="md">
                  {offer.originalBytes / 1_000_000_000} GB
                </Heading>
                <Text mt={2}>{offer.termDays} Tage</Text>
                <Text fontSize="3xl" fontWeight="600" mt={5}>
                  {new Intl.NumberFormat("de-DE", {
                    style: "currency",
                    currency: offer.currency,
                    maximumFractionDigits: 0,
                  }).format(offer.grossCents / 100)}
                </Text>
                <Text fontSize="sm" mt={2}>
                  einmalig
                </Text>
              </Box>
            ))}
          </SimpleGrid>
          <Text mt={6}>
            Die Laufzeit beginnt mit der bestätigten Zahlung. Das genaue Ablaufdatum steht im Album.
            Das Limit gilt für die Originaldateien; es gibt keine automatische Erweiterung.
          </Text>
          {testCheckout ? (
            <Button asChild mt={6} colorPalette="accent">
              <InertiaLink href="/admin">Testalbum erstellen</InertiaLink>
            </Button>
          ) : (
            <Button mt={6} disabled>
              Verkauf noch nicht geöffnet
            </Button>
          )}
          {testCheckout && (
            <Text mt={2}>Nur Testmodus: Es werden keine echten Zahlungen angenommen.</Text>
          )}
        </Box>
        <Box as="section" id="faq" bg="bg" px={{ base: 5, md: 10 }} py={{ base: 14, md: 24 }}>
          <Box maxW="850px" mx="auto">
            <Heading
              as="h2"
              fontFamily="serif"
              fontWeight="400"
              fontSize={{ base: "3xl", md: "5xl" }}
              mb={8}
            >
              Gut zu wissen
            </Heading>
            <Stack gap={7}>
              <Box>
                <Heading as="h3" size="md" mb={2}>
                  Wer kann das Album öffnen?
                </Heading>
                <Text>Nur Personen mit Link und Passwort. Gäste benötigen kein Konto.</Text>
              </Box>
              <Box>
                <Heading as="h3" size="md" mb={2}>
                  Was passiert am Ende der Laufzeit?
                </Heading>
                <Text>
                  Nach Ablauf sind Zugriff und Upload gesperrt. Sichert eure Bilder vorher. Die
                  Löschung aktiver Dateien ist innerhalb von sieben Tagen vorgesehen; bei Störungen
                  kann sie sich verzögern. Sicherungskopien dürfen höchstens 30 Tage ab Erstellung
                  aufbewahrt werden, also bis zu 37 Tage nach Ablauf.
                </Text>
              </Box>
              <Box>
                <Heading as="h3" size="md" mb={2}>
                  Verlängert sich mein Album automatisch?
                </Heading>
                <Text>Nein. Es gibt weder ein Abo noch eine automatische Verlängerung.</Text>
              </Box>
              <Box id="bedingungen">
                <Heading as="h3" size="md" mb={2}>
                  Bedingungen und Datenschutz
                </Heading>
                <Text>
                  {termsURL && privacyURL
                    ? "Die Bedingungen und Datenschutzhinweise findet ihr unten."
                    : "Verbindliche Verkaufsbedingungen, Widerrufsinformationen und Datenschutzhinweise werden vor der Öffnung des Verkaufs bereitgestellt."}
                </Text>
              </Box>
            </Stack>
          </Box>
        </Box>
      </Box>
      <Flex as="footer" maxW="1200px" mx="auto" px={{ base: 5, md: 10 }} py={8} gap={5} wrap="wrap">
        {termsURL ? (
          <Link href={termsURL}>Bedingungen</Link>
        ) : (
          <Link href="#bedingungen">Bedingungen</Link>
        )}
        {privacyURL ? (
          <Link href={privacyURL}>Datenschutz</Link>
        ) : (
          <Link href="#bedingungen">Datenschutz</Link>
        )}
        <Link href="#faq">Häufige Fragen</Link>
        {supportEmail && <Link href={`mailto:${supportEmail}`}>Support</Link>}
        <Link href="/admin">Anmelden</Link>
      </Flex>
    </Box>
  );
}
