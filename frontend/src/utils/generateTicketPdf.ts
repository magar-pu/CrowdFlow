import { PurchasedTicket } from "@/types/ticket";

function escapeHtml(value: unknown): string {
  return String(value ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function formatRupiah(amount: number): string {
  return new Intl.NumberFormat("id-ID", {
    style: "currency",
    currency: "IDR",
    maximumFractionDigits: 0,
  }).format(amount);
}

export function generateTicketPdf(
  ticket: PurchasedTicket,
  orderAmount?: number,
  userEmail?: string
) {
  const startDate = ticket.starts_at ? new Date(ticket.starts_at) : null;
  const formattedDate =
    startDate && !isNaN(startDate.getTime())
      ? startDate.toLocaleDateString("id-ID", {
          weekday: "long",
          year: "numeric",
          month: "long",
          day: "numeric",
          hour: "2-digit",
          minute: "2-digit",
        })
      : "TBA";

  const printWindow = window.open("", "_blank");
  if (!printWindow) {
    alert("Please allow pop-ups in your browser to download or print your booking receipt.");
    return;
  }

  const venueText = [ticket.venue_name, ticket.venue_city]
    .filter(Boolean)
    .join(", ") || "TBA";
  const amountText =
    typeof orderAmount === "number" && orderAmount > 0
      ? formatRupiah(orderAmount)
      : "Confirmed";

  const safeTitle = escapeHtml(ticket.event_title);
  const safeCategory = escapeHtml(ticket.event_category_label || "EVENT TICKET");
  const safeDate = escapeHtml(formattedDate);
  const safeVenue = escapeHtml(venueText);
  const safeEmail = escapeHtml(userEmail || "Verified Buyer");
  const safeOrderId = escapeHtml(ticket.order_id);
  const safeTicketCode = escapeHtml(ticket.ticket_code || ticket.ticket_id);
  const safeSection = escapeHtml(ticket.section || "GA");
  const safeRow = escapeHtml(ticket.row || "-");
  const safeSeat = escapeHtml(ticket.seat_number || "GA");
  const safeAmount = escapeHtml(amountText);

  printWindow.document.write(`
    <!DOCTYPE html>
    <html lang="en">
    <head>
      <meta charset="UTF-8">
      <title>CrowdFlow Booking Receipt - ${safeTitle}</title>
      <style>
        @page {
          size: A4 portrait;
          margin: 0;
        }
        body {
          font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif;
          background: #f8fafc;
          color: #0f172a;
          margin: 0;
          padding: 40px 20px;
          display: flex;
          justify-content: center;
        }
        .receipt-container {
          width: 100%;
          max-width: 620px;
          background: #ffffff;
          border-radius: 16px;
          border: 1px solid #e2e8f0;
          box-shadow: 0 10px 30px rgba(0,0,0,0.08);
          overflow: hidden;
          margin: 0 auto;
        }
        .header {
          background: #090d16;
          color: #ffffff;
          padding: 24px 32px;
          display: flex;
          justify-content: space-between;
          align-items: center;
        }
        .logo {
          font-size: 22px;
          font-weight: 800;
          letter-spacing: -0.5px;
        }
        .logo span {
          color: #3b82f6;
        }
        .badge {
          background: rgba(59, 130, 246, 0.2);
          border: 1px solid rgba(59, 130, 246, 0.4);
          color: #60a5fa;
          padding: 4px 12px;
          border-radius: 999px;
          font-size: 11px;
          font-weight: 700;
          text-transform: uppercase;
          letter-spacing: 1px;
        }
        .content {
          padding: 32px;
        }
        .event-category {
          font-size: 11px;
          font-weight: 700;
          color: #2563eb;
          text-transform: uppercase;
          letter-spacing: 1.5px;
          margin-bottom: 6px;
        }
        .event-title {
          font-size: 24px;
          font-weight: 800;
          margin: 0 0 20px 0;
          color: #0f172a;
          line-height: 1.2;
        }
        .info-grid {
          display: grid;
          grid-template-columns: 1fr 1fr;
          gap: 16px;
          padding: 20px 0;
          border-top: 1px solid #f1f5f9;
          border-bottom: 1px solid #f1f5f9;
          margin-bottom: 24px;
        }
        .info-item label {
          font-size: 11px;
          color: #64748b;
          text-transform: uppercase;
          letter-spacing: 0.5px;
          display: block;
          margin-bottom: 4px;
          font-weight: 600;
        }
        .info-item .value {
          font-size: 13.5px;
          font-weight: 700;
          color: #0f172a;
          display: block;
          word-break: break-word;
        }
        .mono {
          font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
          font-size: 12.5px;
        }
        .seat-box {
          display: grid;
          grid-template-columns: 1fr 1fr 1fr;
          background: #f8fafc;
          border: 1px solid #e2e8f0;
          border-radius: 12px;
          padding: 16px;
          text-align: center;
          margin-bottom: 24px;
        }
        .seat-col {
          border-right: 1px solid #e2e8f0;
        }
        .seat-col:last-child {
          border-right: none;
        }
        .seat-label {
          font-size: 10px;
          color: #64748b;
          text-transform: uppercase;
          font-weight: 700;
          margin-bottom: 4px;
        }
        .seat-val {
          font-size: 18px;
          font-weight: 800;
          color: #0f172a;
        }
        .notice-box {
          padding: 20px 24px;
          background: #eff6ff;
          border: 1px solid #bfdbfe;
          border-radius: 12px;
          margin-bottom: 20px;
          color: #1e3a8a;
        }
        .notice-title {
          font-size: 13px;
          font-weight: 800;
          margin-bottom: 6px;
          text-transform: uppercase;
          letter-spacing: 0.4px;
        }
        .notice-text {
          font-size: 13px;
          line-height: 1.55;
          margin: 0;
        }
        .footer-note {
          font-size: 11px;
          color: #64748b;
          text-align: center;
          line-height: 1.5;
          background: #f1f5f9;
          padding: 12px 16px;
          border-radius: 8px;
        }
        .print-btn-container {
          text-align: center;
          margin-top: 24px;
        }
        .print-btn {
          background: #0f172a;
          color: #ffffff;
          border: none;
          padding: 12px 28px;
          border-radius: 8px;
          font-weight: 700;
          font-size: 14px;
          cursor: pointer;
        }
        .print-btn:hover {
          background: #1e293b;
        }
        @media print {
          body {
            background: #ffffff;
            padding: 0;
          }
          .receipt-container {
            border: none;
            box-shadow: none;
          }
          .print-btn-container {
            display: none;
          }
        }
      </style>
    </head>
    <body>
      <div style="width: 100%; max-width: 620px;">
        <div class="receipt-container">
          <div class="header">
            <div class="logo">Crowd<span>Flow</span></div>
            <div class="badge">OFFICIAL BOOKING RECEIPT</div>
          </div>
          <div class="content">
            <div class="event-category">${safeCategory}</div>
            <h1 class="event-title">${safeTitle}</h1>

            <div class="info-grid">
              <div class="info-item">
                <label>Order ID</label>
                <span class="value mono">${safeOrderId}</span>
              </div>
              <div class="info-item">
                <label>Ticket Code</label>
                <span class="value mono">${safeTicketCode}</span>
              </div>
              <div class="info-item">
                <label>Date &amp; Time</label>
                <span class="value">${safeDate}</span>
              </div>
              <div class="info-item">
                <label>Venue</label>
                <span class="value">${safeVenue}</span>
              </div>
              <div class="info-item">
                <label>Attendee Email</label>
                <span class="value">${safeEmail}</span>
              </div>
              <div class="info-item">
                <label>Amount Paid</label>
                <span class="value" style="color: #16a34a;">${safeAmount}</span>
              </div>
            </div>

            <div class="seat-box">
              <div class="seat-col">
                <div class="seat-label">SECTION</div>
                <div class="seat-val">${safeSection}</div>
              </div>
              <div class="seat-col">
                <div class="seat-label">ROW</div>
                <div class="seat-val">${safeRow}</div>
              </div>
              <div class="seat-col">
                <div class="seat-label">SEAT</div>
                <div class="seat-val">${safeSeat}</div>
              </div>
            </div>

            <div class="notice-box">
              <div class="notice-title">Entry Pass Notice</div>
              <p class="notice-text">
                For venue entry, open your live rotating QR pass in CrowdFlow &rarr; My Tickets (works offline once opened). Static printed QR codes are disabled to prevent counterfeiting.
              </p>
            </div>

            <div class="footer-note">
              This document is your official proof of purchase from CrowdFlow. It is not a scannable entry ticket.
            </div>
          </div>
        </div>

        <div class="print-btn-container">
          <button class="print-btn" onclick="window.print()">Save PDF / Print Receipt</button>
        </div>
      </div>

      <script>
        window.onload = function() {
          setTimeout(function() {
            window.print();
          }, 600);
        };
      </script>
    </body>
    </html>
  `);
  printWindow.document.close();
}
