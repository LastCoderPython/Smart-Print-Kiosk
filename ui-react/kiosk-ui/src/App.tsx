import { useEffect, useRef, useState } from 'react';
import QRCode from 'qrcode';
import './App.css';

// The Kiosk UI runs on the screen attached to the kiosk. It polls the edge
// server and is the single source of truth for the student (D4): price,
// payment QR, print progress, and outcomes all live HERE — the phone only
// uploads.

type JobView = {
  state: string;
  amount_paise?: number;
  pages?: number;
  sheets_done?: number;
  qr_payload?: string;
  expires_at?: string;
};

interface KioskState {
  kiosk_id: string;
  ledger_status: string;
  active_jobs: Record<string, JobView>;
}

const rupees = (paise?: number) =>
  paise == null ? '' : `₹${(paise / 100).toFixed(2)}`;

// Static builds (e.g. on the Pi) have no dev helper: fall back to the address
// the kiosk screen itself was opened with, assuming the phone UI runs on 5174.
const fallbackPhoneUrl = () => {
  const host = window.location.hostname;
  return host && host !== 'localhost' && host !== '127.0.0.1'
    ? `http://${host}:5174`
    : '';
};

const stateLabels: Record<string, string> = {  CREATED: 'Receiving document…',
  UPLOADED: 'Processing document…',
  PRICED: 'Preparing payment…',
  AWAITING_PAYMENT: 'Scan to Pay',
  PAID: 'Payment received!',
  RELEASED: 'Starting print…',
  PRINTING: 'Printing…',
  COMPLETED: 'Done!',
  FAILED: 'Print failed',
  EXPIRED: 'Session expired',
  CANCELLED: 'Cancelled',
  LATE_CREDIT: 'Payment received late',
  REFUNDED: 'Refunded',
};

function QRCanvas({ payload }: { payload: string }) {
  const ref = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    if (ref.current && payload) {
      QRCode.toCanvas(ref.current, payload, { width: 300, margin: 1 }, () => {});
    }
  }, [payload]);
  return <canvas ref={ref} className="qr-canvas" />;
}

function Countdown({ expiresAt }: { expiresAt: string }) {
  const [left, setLeft] = useState(0);
  useEffect(() => {
    const exp = new Date(expiresAt).getTime();
    const iv = setInterval(() => {
      setLeft(Math.max(0, Math.floor((exp - Date.now()) / 1000)));
    }, 250);
    return () => clearInterval(iv);
  }, [expiresAt]);
  const m = Math.floor(left / 60);
  const s = left % 60;
  return <p className="countdown">Expires in {m}:{s.toString().padStart(2, '0')}</p>;
}

function App() {
  const [state, setState] = useState<KioskState | null>(null);
  const [phoneUrl, setPhoneUrl] = useState('');

  useEffect(() => {
    const interval = setInterval(async () => {
      try {
        const res = await fetch('http://localhost:8081/api/state');
        if (res.ok) {
          setState(await res.json());
        }
      } catch {
        // edge server unreachable — keep the last known state
      }
    }, 1000);
    return () => clearInterval(interval);
  }, []);

  // Refresh the connect URL every 5s: DHCP can hand the laptop a new LAN
  // address, and the QR must follow it without restarting anything.
  useEffect(() => {
    let cancelled = false;
    const load = async () => {
      try {
        const res = await fetch('/__connect', { cache: 'no-store' });
        if (res.ok) {
          const data = (await res.json()) as { url?: string | null };
          if (!cancelled && data.url) {
            setPhoneUrl(data.url);
            return;
          }
        }
      } catch {
        // static build / helper unavailable — use the fallback below
      }
      const fallback = fallbackPhoneUrl();
      if (!cancelled && fallback) setPhoneUrl(fallback);
    };
    void load();
    const interval = setInterval(() => void load(), 5000);
    return () => {
      cancelled = true;
      clearInterval(interval);
    };
  }, []);

  const jobs = state?.active_jobs ? Object.entries(state.active_jobs) : [];
  const [jobId, job] = jobs.length > 0 ? jobs[jobs.length - 1] : [null, null];
  const tampered = state?.ledger_status === 'TAMPERED';

  return (
    <div className="kiosk-container">
      <div className="blob blob-1"></div>
      <div className="blob blob-2"></div>

      <header className="kiosk-header">
        <div className="logo">Smart Print Kiosk</div>
        <div className="kiosk-id">ID: {state?.kiosk_id || '…'}</div>
      </header>

      {tampered && (
        <div className="tamper-banner">
          ⚠ This kiosk is locked down for maintenance. Please use another kiosk.
        </div>
      )}

      <main className="kiosk-main">
        <div className="instruction-panel glass-panel">
          <h2>How to Print</h2>
          <div className="step-list">
            <div className="step">
              <div className="step-num">1</div>
              <div className="step-text">
                <h3>Connect to Wi-Fi</h3>
                <p>Connect your phone to <strong>SmartPrint_K001</strong></p>
              </div>
            </div>
            <div className="step">
              <div className="step-num">2</div>
              <div className="step-text">
                <h3>Scan & Upload</h3>
                <p>Scan the QR code on this screen with your phone, then pick your file.</p>
              </div>
            </div>
            <div className="step">
              <div className="step-num">3</div>
              <div className="step-text">
                <h3>Pay via UPI</h3>
                <p>Scan the QR code that appears on this screen.</p>
              </div>
            </div>
          </div>
        </div>

        <div className="dynamic-panel glass-panel">
          {!job && (
            <div className="idle-state">
              <h2>Ready to Print</h2>
              <p>Scan with your phone camera to upload a document.</p>
              {phoneUrl ? (
                <div className="connect-card">
                  <div className="qr-frame connect-qr">
                    <QRCanvas payload={phoneUrl} />
                  </div>
                  <p className="connect-url">{phoneUrl}</p>
                </div>
              ) : (
                <div className="pulse-circle" style={{ marginTop: '2rem' }}></div>
              )}
            </div>
          )}

          {job && job.state === 'AWAITING_PAYMENT' && (
            <div className="payment-state slide-in">
              <h2>{stateLabels[job.state]}</h2>
              <p className="price">{rupees(job.amount_paise)}</p>
              <p className="note">
                {job.pages} page{job.pages === 1 ? '' : 's'} · Job {jobId}
              </p>
              <div className="qr-frame">
                <QRCanvas payload={job.qr_payload || ''} />
              </div>
              <p className="instructions">Scan with PhonePe, GPay, or Paytm</p>
              {job.expires_at && <Countdown expiresAt={job.expires_at} />}
            </div>
          )}

          {job && (job.state === 'PRINTING') && (
            <div className="printing-state">
              <div className="printer-anim">🖨️</div>
              <h2>{stateLabels[job.state]}</h2>
              {job.pages ? (
                <p>Page {Math.min((job.sheets_done || 0) + 1, job.pages)} of {job.pages}</p>
              ) : (
                <p>Please wait…</p>
              )}
            </div>
          )}

          {job && job.state === 'COMPLETED' && (
            <div className="success-state zoom-in">
              <div className="check-circle">✓</div>
              <h2>Printing Complete</h2>
              <p>Please collect your document.</p>
            </div>
          )}

          {job && job.state === 'PAID' && (
            <div className="success-state zoom-in">
              <div className="check-circle">✓</div>
              <h2>Payment Successful</h2>
              <p>Releasing your print…</p>
            </div>
          )}

          {job && (job.state === 'RELEASED' || job.state === 'CREATED' || job.state === 'UPLOADED' || job.state === 'PRICED') && (
            <div className="processing-state">
              <div className="spinner"></div>
              <h2>{stateLabels[job.state]}</h2>
            </div>
          )}

          {job && job.state === 'FAILED' && (
            <div className="error-state">
              <h2>😞 We're sorry</h2>
              <p>Your document could not be printed.</p>
              <p className="note">You will get a refund — show this job id to support: {jobId}</p>
            </div>
          )}

          {job && (job.state === 'EXPIRED' || job.state === 'CANCELLED') && (
            <div className="idle-state">
              <h2>{stateLabels[job.state]}</h2>
              <p>Connect your phone to start again.</p>
            </div>
          )}

          {job && (job.state === 'LATE_CREDIT' || job.state === 'REFUNDED') && (
            <div className="success-state">
              <h2>{stateLabels[job.state]}</h2>
              <p className="note">Job {jobId} — handled by support.</p>
            </div>
          )}
        </div>
      </main>

      <footer className="kiosk-footer">Powered by Antigravity Edge</footer>
    </div>
  );
}

export default App;
