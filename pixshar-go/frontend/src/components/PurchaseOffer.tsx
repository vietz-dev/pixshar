import { useEffect, useState } from "react";
import { useTranslations } from "next-intl";
import { Box, Button, Heading, Stack, Text } from "@chakra-ui/react";

type Offer = {
  id: string;
  version: number;
  originalBytes: number;
  termDays: number;
  grossCents: number;
  currency: string;
};

export default function PurchaseOffer({
  eventId,
  onChanged,
}: {
  eventId: string;
  onChanged: () => void;
}) {
  const t = useTranslations("admin.eventDetail.offer");
  const [offers, setOffers] = useState<Offer[]>([]);
  const [selected, setSelected] = useState("");
  const [error, setError] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    fetch("/api/album-offers", { signal: controller.signal })
      .then((response) => {
        if (!response.ok) throw new Error("Unavailable");
        return response.json() as Promise<Offer[]>;
      })
      .then(setOffers)
      .catch(() => {
        if (!controller.signal.aborted) setError(true);
      });
    return () => controller.abort();
  }, []);
  async function submit(event: React.FormEvent) {
    event.preventDefault();
    const offer = offers.find((item) => item.id === selected);
    if (!offer) return;
    setBusy(true);
    setError(false);
    try {
      const response = await fetch(`/api/events/${eventId}/purchase`, {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ offerId: offer.id, version: offer.version }),
      });
      if (!response.ok) throw new Error("Unavailable");
      onChanged();
    } catch {
      setError(true);
      onChanged();
    } finally {
      setBusy(false);
    }
  }
  return (
    <Box
      as="form"
      onSubmit={submit}
      borderWidth="1px"
      borderColor="border"
      borderRadius="card"
      p={5}
      mb={4}
    >
      <Heading as="h2" size="md" mb={3}>
        {t("heading")}
      </Heading>
      <Text mb={4}>{t("terms")}</Text>
      <fieldset disabled={busy}>
        <legend>{t("choose")}</legend>
        <Stack gap={3} mt={3}>
          {offers.map((offer) => (
            <label key={`${offer.id}-${offer.version}`}>
              <input
                type="radio"
                name="offer"
                value={offer.id}
                checked={selected === offer.id}
                onChange={() => setSelected(offer.id)}
                required
              />{" "}
              {t("option", {
                size: offer.originalBytes / 1_000_000_000,
                days: offer.termDays,
                price: new Intl.NumberFormat(undefined, {
                  style: "currency",
                  currency: offer.currency,
                }).format(offer.grossCents / 100),
              })}
            </label>
          ))}
        </Stack>
      </fieldset>
      {error && (
        <Text role="alert" color="danger" mt={3}>
          {t("error")}
        </Text>
      )}
      <Button
        type="submit"
        disabled={!selected || busy}
        loading={busy}
        colorPalette="accent"
        mt={4}
      >
        {t("confirm")}
      </Button>
    </Box>
  );
}
