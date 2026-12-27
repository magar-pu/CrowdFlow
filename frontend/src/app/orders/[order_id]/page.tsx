"use client";

import { useState, useEffect, useCallback, useRef } from "react";
import { useParams } from "next/navigation";
import Link from "next/link";
import {
  AlertCircle,
  ChevronLeft,
  ChevronRight,
  Clock,
  Loader2,
  RefreshCw,
  WifiOff,
} from "lucide-react";
import { Navbar } from "@/components/layout/Navbar";
import { PurchaseSuccessHeader } from "@/components/your-ticket/PurchaseSuccessHeader";
import { DigitalTicketCard } from "@/components/your-ticket/DigitalTicketCard";
import { TicketActions } from "@/components/your-ticket/TicketActions";
import {
  getOrderStatus,
  type OrderStatusResponse,
  type OrderTicket,
} from "@/lib/api/payment";
import {
  getVaultTicketsByOrder,
  type VaultTicketRecord,
} from "@/lib/ticketVault";
import { generateTicketPdf } from "@/utils/generateTicketPdf";
import { formatIDR } from "@/lib/pricing";
import type { PurchasedTicket } from "@/types/ticket";

const POLL_INTERVAL_MS = 2000;
const MAX_POLL_ATTEMPTS = 15;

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

function mapOrderTicketToPurchased(
  ticket: OrderTicket,
  order: OrderStatusResponse
): PurchasedTicket {
  const parsed = parseSeatFields(ticket.seatLabel, ticket.row, ticket.seatNumber);
  return {
    ticket_id: ticket.id,
    order_id: ticket.orderId || order.order_id,
    event_id: String(ticket.eventId || order.event_id),
    event_title: ticket.eventName || order.event_title,
    event_category_label: ticket.tierName || "Event Ticket",
    cover_image_url: ticket.coverImageUrl || order.cover_image_url || "",
    starts_at: ticket.eventStart || order.event_start || "",
    venue_name: ticket.venueName || order.venue_name || "",
    venue_city: ticket.venueCity || order.venue_city || "",
    section: ticket.tierName || "GA",
    row: parsed.row,
    seat_number: parsed.seat_number,
    ticket_code: `CF-${ticket.id.substring(0, 8).toUpperCase()}`,
    qr_payload: "",
  };
}

function mapVaultTicketToPurchased(record: VaultTicketRecord): PurchasedTicket {
  const parsed = parseSeatFields(record.seatLabel, record.row, record.seatNumber);
  return {
    ticket_id: record.ticketId,
    order_id: record.orderId,
    event_id: "",
    event_title: record.eventName || "Event Ticket",
    event_category_label: record.tierName || "Event Ticket",
    cover_image_url: record.coverImageUrl || "",
    starts_at: record.eventStart || "",
    venue_name: record.venueName || "",
    venue_city: record.venueCity || "",
    section: record.tierName || "GA",
    row: parsed.row,
    seat_number: parsed.seat_number,
    ticket_code: `CF-${record.ticketId.substring(0, 8).toUpperCase()}`,
    qr_payload: "",
  };
}

export default function OrderPage() {
  const params = useParams<{ order_id: string }>();
  const orderIdParam = Array.isArray(params?.order_id)
    ? params.order_id[0]
    : params?.order_id || "";

  const [loading, setLoading] = useState(true);
  const [order, setOrder] = useState<OrderStatusResponse | null>(null);
  const [tickets, setTickets] = useState<PurchasedTicket[]>([]);
  const [activeIndex, setActiveIndex] = useState(0);
  const [isOfflineFallback, setIsOfflineFallback] = useState(false);
  const [offlineAmount, setOfflineAmount] = useState(0);
  const [offlineEmail, setOfflineEmail] = useState("");
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [pollTimedOut, setPollTimedOut] = useState(false);
  const [isCheckingAgain, setIsCheckingAgain] = useState(false);

  const pollTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const pollAttemptsRef = useRef(0);
  const isMountedRef = useRef(true);

  const clearPollTimer = useCallback(() => {
    if (pollTimerRef.current) {
      clearTimeout(pollTimerRef.current);
      pollTimerRef.current = null;
    }
  }, []);

  const tryOfflineFallback = useCallback(async (orderId: string): Promise<boolean> => {
    const vaulted = await getVaultTicketsByOrder(orderId);
    if (!isMountedRef.current) return false;
    if (vaulted.length > 0) {
      const mapped = vaulted.map(mapVaultTicketToPurchased);
      const total = vaulted.reduce((sum, item) => sum + (item.unitPrice || 0), 0);
      const email = vaulted.find((item) => item.attendeeEmail)?.attendeeEmail || "";
      setTickets(mapped);
      setActiveIndex(0);
      setIsOfflineFallback(true);
      setOfflineAmount(total);
      setOfflineEmail(email);
      setErrorMessage(null);
      setLoading(false);
      return true;
    }
    return false;
  }, []);

  const fetchOrder = useCallback(
    async (isPoll: boolean) => {
      if (!orderIdParam) {
        setErrorMessage("Invalid order ID.");
        setLoading(false);
        return;
      }

      if (!isPoll) {
        setPollTimedOut(false);
        pollAttemptsRef.current = 0;
      }

      try {
        const res = await getOrderStatus(orderIdParam);
        if (!isMountedRef.current) return;

        if (!res.success || !res.data) {
          if (!isPoll) {
            if (res.error?.code === "NETWORK_ERROR") {
              const recovered = await tryOfflineFallback(orderIdParam);
              if (recovered) return;
            }
            setErrorMessage(
              res.error?.message || "We couldn't find this order."
            );
            setLoading(false);
          } else {
            setPollTimedOut(true);
          }
          return;
        }

        const data = res.data;
        setOrder(data);
        setIsOfflineFallback(false);
        setErrorMessage(null);

        if (data.status === "paid") {
          const mapped = (data.tickets || []).map((t) =>
            mapOrderTicketToPurchased(t, data)
          );
          setTickets(mapped);
          setActiveIndex((prev) => (prev < mapped.length ? prev : 0));
          clearPollTimer();
          setLoading(false);
          return;
        }

        if (data.status === "pending") {
          setLoading(false);
          if (pollAttemptsRef.current < MAX_POLL_ATTEMPTS) {
            pollAttemptsRef.current += 1;
            pollTimerRef.current = setTimeout(() => {
              fetchOrder(true);
            }, POLL_INTERVAL_MS);
          } else {
            setPollTimedOut(true);
          }
          return;
        }

        // failed / expired / refunded
        clearPollTimer();
        setLoading(false);
      } catch {
        if (!isMountedRef.current) return;
        const recovered = await tryOfflineFallback(orderIdParam);
        if (!recovered && !isPoll) {
          setErrorMessage(
            "Unable to reach CrowdFlow. Please check your connection and try again."
          );
          setLoading(false);
        }
      } finally {
        if (isMountedRef.current) {
          setIsCheckingAgain(false);
        }
      }
    },
    [orderIdParam, clearPollTimer, tryOfflineFallback]
  );

  useEffect(() => {
    isMountedRef.current = true;
    setLoading(true);
    fetchOrder(false);

    return () => {
      isMountedRef.current = false;
      clearPollTimer();
    };
  }, [fetchOrder, clearPollTimer]);

  function handleCheckAgain() {
    clearPollTimer();
    setIsCheckingAgain(true);
    setPollTimedOut(false);
    pollAttemptsRef.current = 0;
    fetchOrder(false);
  }

  const activeTicket = tickets[activeIndex] || null;
  const amountPaid = isOfflineFallback ? offlineAmount : order?.gross_amount ?? 0;
  const buyerEmail = isOfflineFallback
    ? offlineEmail
    : order?.purchaser_email ?? "";

  function handleDownloadPdf() {
    if (!activeTicket) return;
    generateTicketPdf(activeTicket, amountPaid, buyerEmail);
  }

  async function handleShare() {
    if (!activeTicket) return;
    const shareData = {
      title: activeTicket.event_title,
      text: `I'm going to ${activeTicket.event_title}!`,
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
          <div className="flex w-full max-w-[420px] flex-col items-center gap-4 rounded-2xl border border-border-subtle bg-surface-white p-8 text-center shadow-sm">
            <Loader2 className="h-10 w-10 animate-spin text-primary" />
            <div>
              <h1 className="font-headline-sm text-headline-sm font-bold text-text-primary">
                Loading your order…
              </h1>
              <p className="mt-1 font-body-sm text-body-sm text-text-secondary">
                Verifying order status and preparing your tickets.
              </p>
            </div>
          </div>
        )}

        {!loading && errorMessage && !activeTicket && (
          <div className="flex w-full max-w-md flex-col items-center rounded-2xl border border-border-subtle bg-surface-white p-8 text-center shadow-sm">
            <AlertCircle className="mb-3 h-12 w-12 text-red-500" />
            <h1 className="font-headline-sm text-headline-sm font-bold text-text-primary">
              Order Unavailable
            </h1>
            <p className="mt-2 font-body-md text-body-md text-text-secondary">
              {errorMessage}
            </p>
            <div className="mt-6 flex flex-wrap items-center justify-center gap-3">
              <button
                type="button"
                onClick={handleCheckAgain}
                className="inline-flex items-center gap-2 rounded-xl bg-primary px-5 py-2.5 font-label-md text-label-md text-on-primary transition-opacity hover:opacity-90"
              >
                <RefreshCw size={16} />
                Try again
              </button>
              <Link
                href="/orders"
                className="rounded-xl border border-border-subtle bg-surface-white px-5 py-2.5 font-label-md text-label-md text-text-primary hover:bg-surface-container-low"
              >
                My Orders
              </Link>
            </div>
          </div>
        )}

        {!loading && order && order.status === "pending" && (
          <div className="flex w-full max-w-md flex-col items-center rounded-2xl border border-amber-200 bg-surface-white p-8 text-center shadow-sm">
            <div className="mb-4 flex h-14 w-14 items-center justify-center rounded-full bg-amber-50 text-amber-600">
              {pollTimedOut ? (
                <Clock className="h-7 w-7" />
              ) : (
                <Loader2 className="h-7 w-7 animate-spin" />
              )}
            </div>
            <h1 className="font-headline-sm text-headline-sm font-bold text-text-primary">
              Confirming your payment…
            </h1>
            <p className="mt-2 font-body-md text-body-md text-text-secondary">
              {pollTimedOut
                ? "Your payment is still being processed by the payment provider. Once confirmed, your tickets will appear here."
                : `Waiting for payment confirmation for ${order.event_title}. This page updates automatically.`}
            </p>
            <p className="mt-3 rounded-lg bg-surface-container-low px-3 py-1.5 font-mono text-xs text-text-secondary">
              Order ID: {order.order_id}
            </p>
            <div className="mt-6 flex flex-wrap items-center justify-center gap-3">
              {pollTimedOut && (
                <button
                  type="button"
                  onClick={handleCheckAgain}
                  disabled={isCheckingAgain}
                  className="inline-flex items-center gap-2 rounded-xl bg-primary px-5 py-2.5 font-label-md text-label-md text-on-primary transition-opacity hover:opacity-90 disabled:opacity-60"
                >
                  <RefreshCw
                    size={16}
                    className={isCheckingAgain ? "animate-spin" : ""}
                  />
                  Check status again
                </button>
              )}
              <Link
                href="/orders"
                className="rounded-xl border border-border-subtle bg-surface-white px-5 py-2.5 font-label-md text-label-md text-text-primary hover:bg-surface-container-low"
              >
                View My Orders
              </Link>
            </div>
          </div>
        )}

        {!loading && order && order.status === "refund_pending" && (
          <div className="flex w-full max-w-md flex-col items-center rounded-2xl border border-amber-200 bg-surface-white p-8 text-center shadow-sm">
            <div className="mb-4 flex h-14 w-14 items-center justify-center rounded-full bg-amber-50 text-amber-600">
              <Clock className="h-7 w-7" />
            </div>
            <h1 className="font-headline-sm text-headline-sm font-bold text-text-primary">
              We&apos;re refunding your payment
            </h1>
            <p className="mt-2 font-body-md text-body-md text-text-secondary">
              Your payment for {order.event_title} arrived after your reservation ended, and those tickets were no longer available. No tickets were issued. Our team will refund your payment of {formatIDR(order.gross_amount)}.
            </p>
            <p className="mt-3 rounded-lg bg-surface-container-low px-3 py-1.5 font-mono text-xs text-text-secondary">
              Order ID: {order.order_id}
            </p>
            <p className="mt-2 font-body-md text-body-md text-text-secondary">
              Quote this Order ID if you contact support.
            </p>
            <div className="mt-6 flex flex-wrap items-center justify-center gap-3">
              <Link
                href="/orders"
                className="rounded-xl border border-border-subtle bg-surface-white px-5 py-2.5 font-label-md text-label-md text-text-primary hover:bg-surface-container-low"
              >
                Back to My Orders
              </Link>
            </div>
          </div>
        )}

        {!loading &&
          order &&
          (order.status === "failed" ||
            order.status === "expired" ||
            order.status === "refunded") && (
            <div className="flex w-full max-w-md flex-col items-center rounded-2xl border border-red-200 bg-surface-white p-8 text-center shadow-sm">
              <AlertCircle className="mb-3 h-12 w-12 text-red-500" />
              <h1 className="font-headline-sm text-headline-sm font-bold text-text-primary">
                {order.status === "expired"
                  ? "Order Expired"
                  : order.status === "refunded"
                    ? "Order Refunded"
                    : "Payment Failed"}
              </h1>
              <p className="mt-2 font-body-md text-body-md text-text-secondary">
                {order.status === "expired"
                  ? "Your payment window expired before payment was completed. Any held seats have been released."
                  : order.status === "refunded"
                    ? "This order has been refunded and its tickets are no longer valid for entry."
                    : "We could not complete the payment for this order. Please try booking again."}
              </p>
              <div className="mt-6 flex flex-wrap items-center justify-center gap-3">
                {order.event_id > 0 && order.status !== "refunded" && (
                  <Link
                    href={`/events/${order.event_id}/seats`}
                    className="rounded-xl bg-primary px-5 py-2.5 font-label-md text-label-md text-on-primary transition-opacity hover:opacity-90"
                  >
                    Select seats again
                  </Link>
                )}
                <Link
                  href="/orders"
                  className="rounded-xl border border-border-subtle bg-surface-white px-5 py-2.5 font-label-md text-label-md text-text-primary hover:bg-surface-container-low"
                >
                  Back to My Orders
                </Link>
              </div>
            </div>
          )}

        {!loading &&
          order &&
          order.status === "paid" &&
          tickets.length === 0 && (
            <div className="flex w-full max-w-md flex-col items-center rounded-2xl border border-border-subtle bg-surface-white p-8 text-center shadow-sm">
              <Loader2 className="mb-3 h-10 w-10 animate-spin text-primary" />
              <h1 className="font-headline-sm text-headline-sm font-bold text-text-primary">
                Issuing your tickets…
              </h1>
              <p className="mt-2 font-body-md text-body-md text-text-secondary">
                Payment is confirmed. Your tickets are being finalized — check back in a moment.
              </p>
              <button
                type="button"
                onClick={handleCheckAgain}
                className="mt-6 inline-flex items-center gap-2 rounded-xl bg-primary px-5 py-2.5 font-label-md text-label-md text-on-primary hover:opacity-90"
              >
                <RefreshCw size={16} />
                Refresh
              </button>
            </div>
          )}

        {!loading && activeTicket && (isOfflineFallback || order?.status === "paid") && (
          <>
            {isOfflineFallback ? (
              <div className="mb-stack-lg flex max-w-lg flex-col items-center text-center">
                <div className="mb-3 inline-flex items-center gap-1.5 rounded-full border border-amber-200 bg-amber-50 px-3 py-1 text-xs font-semibold text-amber-800">
                  <WifiOff size={14} />
                  Offline mode — showing saved tickets
                </div>
                <h1 className="mb-2 font-headline-lg text-headline-lg text-primary">
                  {activeTicket.event_title}
                </h1>
                <p className="font-body-md text-body-md text-text-secondary">
                  Loaded securely from your device vault for venue entry.
                </p>
              </div>
            ) : (
              <PurchaseSuccessHeader
                event_title={order?.event_title || activeTicket.event_title}
                amount_paid={amountPaid}
                user_email={buyerEmail}
              />
            )}

            {tickets.length > 1 && (
              <div className="mb-5 flex w-full max-w-[420px] flex-col items-center gap-3">
                <div className="flex w-full items-center justify-between">
                  <button
                    type="button"
                    onClick={() =>
                      setActiveIndex((prev) =>
                        prev > 0 ? prev - 1 : tickets.length - 1
                      )
                    }
                    className="inline-flex items-center gap-1 rounded-lg border border-border-subtle bg-surface-white px-3 py-1.5 text-xs font-semibold text-text-primary hover:bg-surface-container-low"
                  >
                    <ChevronLeft size={16} />
                    Prev
                  </button>
                  <span className="text-xs font-semibold text-text-secondary">
                    Ticket {activeIndex + 1} of {tickets.length}
                  </span>
                  <button
                    type="button"
                    onClick={() =>
                      setActiveIndex((prev) =>
                        prev < tickets.length - 1 ? prev + 1 : 0
                      )
                    }
                    className="inline-flex items-center gap-1 rounded-lg border border-border-subtle bg-surface-white px-3 py-1.5 text-xs font-semibold text-text-primary hover:bg-surface-container-low"
                  >
                    Next
                    <ChevronRight size={16} />
                  </button>
                </div>

                <div className="flex flex-wrap items-center justify-center gap-1.5">
                  {tickets.map((t, idx) => (
                    <button
                      key={t.ticket_id}
                      type="button"
                      onClick={() => setActiveIndex(idx)}
                      className={`rounded-full px-3 py-1 text-xs font-semibold transition-colors ${
                        idx === activeIndex
                          ? "bg-primary text-on-primary"
                          : "border border-border-subtle bg-surface-white text-text-secondary hover:bg-surface-container-low"
                      }`}
                    >
                      #{idx + 1} {t.seat_number && t.seat_number !== "GA" ? `(${t.seat_number})` : t.section}
                    </button>
                  ))}
                </div>
              </div>
            )}

            <DigitalTicketCard key={activeTicket.ticket_id} ticket={activeTicket} />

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
