"use client";

import { useState, useEffect } from "react";
import { useParams } from "next/navigation";
import Link from "next/link";
import { AlertCircle, Loader2, WifiOff } from "lucide-react";
import { Navbar } from "@/components/layout/Navbar";
import { PurchaseSuccessHeader } from "@/components/your-ticket/PurchaseSuccessHeader";
import { DigitalTicketCard } from "@/components/your-ticket/DigitalTicketCard";
import { TicketActions } from "@/components/your-ticket/TicketActions";
import { getMyTickets, type UserTicket } from "@/lib/api/tickets";
import { getVaultTicket, type VaultTicketRecord } from "@/lib/ticketVault";
import { generateTicketPdf } from "@/utils/generateTicketPdf";
import type { PurchasedTicket } from "@/types/ticket";

function parseSeatFields(
  seatLabel?: string,
  explicitRow?: string,
  explicitSeatNumber?: string
): { row: string; seat_number: string } {
  const row = explicitRow?.trim() || "";
  const seatNumber = explicitSeatNumber?.trim() || "";
  if (row || seatNumber) {
    return { row: row || "-", seat_number: seatNumber || "GA" };
  }

  const label = seatLabel?.trim() || "";
  if (!label) {
    return { row: "-", seat_number: "GA" };
  }

  const rowSeatMatch = label.match(/row\s*([A-Za-z0-9]+)\s*[-,/]?\s*seat\s*([A-Za-z0-9]+)/i);
  if (rowSeatMatch) {
    return { row: rowSeatMatch[1], seat_number: rowSeatMatch[2] };
  }

  const dashMatch = label.match(/^([A-Za-z]+)-(\d+)$/);
  if (dashMatch) {
    return { row: dashMatch[1], seat_number: dashMatch[2] };
  }

  return { row: "-", seat_number: label };
}

function mapUserTicket(t: UserTicket): PurchasedTicket {
  const parsed = parseSeatFields(t.seatLabel, t.row, t.seatNumber);
  return {
    ticket_id: t.id,
    order_id: t.orderId,
    event_id: String(t.eventId),
    event_title: t.eventName,
    event_category_label: t.tierName || "Event Ticket",
    cover_image_url: t.coverImageUrl || "",
    starts_at: t.eventStart || t.createdAt || "",
    venue_name: t.venueName || "",
    venue_city: t.venueCity || "",
    section: t.tierName || "GA",
    row: parsed.row,
    seat_number: parsed.seat_number,
    ticket_code: `CF-${t.id.substring(0, 8).toUpperCase()}`,
    qr_payload: "",
  };
}

function mapVaultTicket(v: VaultTicketRecord): PurchasedTicket {
  const parsed = parseSeatFields(v.seatLabel, v.row, v.seatNumber);
  return {
    ticket_id: v.ticketId,
    order_id: v.orderId,
    event_id: "",
    event_title: v.eventName,
    event_category_label: v.tierName || "Event Ticket",
    cover_image_url: v.coverImageUrl || "",
    starts_at: v.eventStart || "",
    venue_name: v.venueName || "",
    venue_city: v.venueCity || "",
    section: v.tierName || "GA",
    row: parsed.row,
    seat_number: parsed.seat_number,
    ticket_code: `CF-${v.ticketId.substring(0, 8).toUpperCase()}`,
    qr_payload: "",
  };
}

export default function EventTicketSlugPage() {
  const params = useParams<{ event_slug: string; ticket_id: string }>();
  const ticketIdParam = Array.isArray(params?.ticket_id)
    ? params.ticket_id[0]
    : params?.ticket_id || "";

  const [loading, setLoading] = useState(true);
  const [currentTicket, setCurrentTicket] = useState<PurchasedTicket | null>(null);
  const [orderAmount, setOrderAmount] = useState<number>(0);
  const [userEmail, setUserEmail] = useState<string>("");
  const [isOfflineFallback, setIsOfflineFallback] = useState(false);

  useEffect(() => {
    let isMounted = true;

    async function loadTicket() {
      if (!ticketIdParam) {
        if (isMounted) setLoading(false);
        return;
      }

      setLoading(true);
      try {
        const res = await getMyTickets();
        if (!isMounted) return;

        if (res.success && res.data?.tickets) {
          const matched = res.data.tickets.find(
            (t: UserTicket) => t.id === ticketIdParam
          );
          if (matched) {
            setCurrentTicket(mapUserTicket(matched));
            setOrderAmount(matched.unitPrice || 0);
            setUserEmail(matched.attendeeEmail || "");
            setIsOfflineFallback(false);
            setLoading(false);
            return;
          }
          // Authenticated response succeeded without this ticket: only fall back if offline error
          if (res.error?.code !== "NETWORK_ERROR") {
            setCurrentTicket(null);
            setLoading(false);
            return;
          }
        }

        // Offline / network failure fallback to IndexedDB vault
        const vaulted = await getVaultTicket(ticketIdParam);
        if (!isMounted) return;
        if (vaulted) {
          setCurrentTicket(mapVaultTicket(vaulted));
          setOrderAmount(vaulted.unitPrice || 0);
          setUserEmail(vaulted.attendeeEmail || "");
          setIsOfflineFallback(true);
        } else {
          setCurrentTicket(null);
        }
      } catch {
        const vaulted = await getVaultTicket(ticketIdParam);
        if (!isMounted) return;
        if (vaulted) {
          setCurrentTicket(mapVaultTicket(vaulted));
          setOrderAmount(vaulted.unitPrice || 0);
          setUserEmail(vaulted.attendeeEmail || "");
          setIsOfflineFallback(true);
        } else {
          setCurrentTicket(null);
        }
      } finally {
        if (isMounted) setLoading(false);
      }
    }

    loadTicket();
    return () => {
      isMounted = false;
    };
  }, [ticketIdParam]);

  function handleDownloadPdf() {
    if (!currentTicket) return;
    generateTicketPdf(currentTicket, orderAmount, userEmail);
  }

  async function handleShare() {
    if (!currentTicket) return;
    const shareData = {
      title: currentTicket.event_title,
      text: `I'm going to ${currentTicket.event_title}!`,
      url: typeof window !== "undefined" ? window.location.href : "",
    };
    if (typeof navigator !== "undefined" && navigator.share) {
      try {
        await navigator.share(shareData);
      } catch {
        // User cancelled share
      }
    }
  }

  return (
    <div className="flex min-h-screen flex-col bg-background">
      <Navbar active_href="" />

      <main className="mx-auto flex w-full max-w-container-max flex-grow flex-col items-center justify-center px-margin-mobile py-section-gap md:px-margin-desktop">
        {loading && (
          <div className="flex w-full max-w-[420px] flex-col items-center gap-3 rounded-2xl border border-border-subtle bg-surface-white p-8 text-center shadow-sm">
            <Loader2 className="h-9 w-9 animate-spin text-primary" />
            <p className="font-body-md text-body-md text-text-secondary">
              Loading your ticket…
            </p>
          </div>
        )}

        {!loading && !currentTicket && (
          <div className="flex w-full max-w-md flex-col items-center rounded-2xl border border-border-subtle bg-surface-white p-8 text-center shadow-sm">
            <AlertCircle className="mb-3 h-12 w-12 text-red-500" />
            <h1 className="font-headline-sm text-headline-sm font-bold text-text-primary">
              Ticket not found
            </h1>
            <p className="mt-2 font-body-md text-body-md text-text-secondary">
              We couldn&apos;t find this ticket in your account or on this device.
            </p>
            <Link
              href="/my-tickets"
              className="mt-6 rounded-xl bg-primary px-5 py-2.5 font-label-md text-label-md text-on-primary transition-opacity hover:opacity-90"
            >
              Go to My Tickets
            </Link>
          </div>
        )}

        {!loading && currentTicket && (
          <>
            {isOfflineFallback || orderAmount <= 0 ? (
              <div className="mb-stack-lg flex max-w-lg flex-col items-center text-center">
                {isOfflineFallback && (
                  <div className="mb-3 inline-flex items-center gap-1.5 rounded-full border border-amber-200 bg-amber-50 px-3 py-1 text-xs font-semibold text-amber-800">
                    <WifiOff size={14} />
                    Offline mode — loaded from device vault
                  </div>
                )}
                <h1 className="mb-2 font-headline-lg text-headline-lg text-primary">
                  {currentTicket.event_title}
                </h1>
                <p className="font-body-md text-body-md text-text-secondary">
                  Show this live rotating pass at the venue entrance.
                </p>
              </div>
            ) : (
              <PurchaseSuccessHeader
                event_title={currentTicket.event_title}
                amount_paid={orderAmount}
                user_email={userEmail}
              />
            )}

            <DigitalTicketCard key={currentTicket.ticket_id} ticket={currentTicket} />

            <TicketActions
              on_download_pdf={handleDownloadPdf}
              on_share={handleShare}
            />
          </>
        )}
      </main>
    </div>
  );
}
