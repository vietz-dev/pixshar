import { useState } from "react";
import { Box, Button, Flex, Heading, Image, Link, Text } from "@chakra-ui/react";
import wedding from "@/assets/demo-wedding.jpg";
import reception from "@/assets/demo-reception.jpg";
import PhotoGrid from "@/components/PhotoGrid";
import Lightbox from "@/components/Lightbox";

const photos = [
  { id: "flowers", thumbUrl: wedding, displayUrl: wedding, photographerName: "Céline Druguet" },
  {
    id: "reception",
    thumbUrl: reception,
    displayUrl: reception,
    photographerName: "Jonathan Borba",
  },
];

export default function Demo() {
  const [index, setIndex] = useState<number | null>(null);
  return (
    <Box
      lang="de"
      bg="surface"
      color="fg"
      minH="100vh"
      _motionReduce={{ "& *": { transition: "none !important", animation: "none !important" } }}
    >
      <Box className="pixshar-print-hide" maxW="960px" mx="auto" px={{ base: 5, md: 10 }} py={8}>
        <Flex as="nav" justify="space-between" gap={4} wrap="wrap">
          <Link href="/">← Zur Startseite</Link>
          <Button variant="outline" onClick={() => window.print()}>
            Demo-QR drucken
          </Button>
        </Flex>
        <Box as="main" pt={{ base: 12, md: 20 }}>
          <Text fontWeight="600" fontSize="sm">
            Ein Beispielalbum
          </Text>
          <Heading
            as="h1"
            fontFamily="serif"
            fontWeight="400"
            fontSize={{ base: "4xl", md: "6xl" }}
            mt={4}
          >
            Ein Tag voller Erinnerungen
          </Heading>
          <Text mt={4} maxW="38rem">
            Dies ist eine öffentliche Vorschau mit lizenzierten Beispielfotos. Hier werden keine
            Bilder hochgeladen oder gespeichert.
          </Text>
          <Box mt={8}>
            <PhotoGrid
              photos={photos}
              layout="masonry"
              onPhotoClick={(_, selected) => setIndex(selected)}
            />
          </Box>
          {index !== null && (
            <Lightbox
              photos={photos.map((photo) => ({
                id: photo.id,
                url: photo.displayUrl,
                photographerName: photo.photographerName,
              }))}
              index={index}
              onClose={() => setIndex(null)}
              onNext={() => setIndex((index + 1) % photos.length)}
              onPrev={() => setIndex((index + photos.length - 1) % photos.length)}
            />
          )}
          <Text fontSize="sm" mt={2}>
            Fotos: Céline Druguet und Jonathan Borba / Unsplash
          </Text>
          <Text mt={8}>
            Im eigenen Album laden Gäste ihre Bilder nach Eingabe des Passworts ohne Konto hoch.
          </Text>
          <Link href="/" textDecoration="underline" display="inline-block" mt={6}>
            Mehr über Pixshar erfahren
          </Link>
        </Box>
      </Box>
      <Box id="pixshar-qr-print-sheet">
        <Heading as="h1">Pixshar-Demo</Heading>
        <Text mt={3}>Beispielalbum ansehen</Text>
        <Image
          src="/demo/qr"
          alt="QR-Code zum öffentlichen Beispielalbum"
          width="256px"
          height="256px"
          my={5}
        />
        <Text>Der QR-Code führt zum öffentlichen Beispielalbum.</Text>
      </Box>
    </Box>
  );
}
