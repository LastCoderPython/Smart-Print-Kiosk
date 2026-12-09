import { useState, useRef } from 'react';
import './App.css';

type SessionState = 'IDLE' | 'FILE_SELECTED' | 'UPLOADING' | 'COMPLETE' | 'ERROR';

function App() {
  const [state, setState] = useState<SessionState>('IDLE');
  const [file, setFile] = useState<File | null>(null);
  const [errorMsg, setErrorMsg] = useState('');
  const [jobRef, setJobRef] = useState('');
  const fileInputRef = useRef<HTMLInputElement>(null);

  const handleFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    if (e.target.files && e.target.files.length > 0) {
      setFile(e.target.files[0]);
      setState('FILE_SELECTED');
      setErrorMsg('');
    }
  };

  const handleUpload = async () => {
    if (!file) return;

    setState('UPLOADING');
    const formData = new FormData();
    formData.append('file', file);
    // NOTE: no mac_address field — the kiosk identifies the device from the
    // Wi-Fi lease (dnsmasq). A client-supplied MAC would be spoofable.

    try {
      const res = await fetch('/session/file', {
        method: 'POST',
        body: formData,
      });

      if (!res.ok) {
        const errData = await res.json().catch(() => null);
        throw new Error(errData?.message || 'Upload failed');
      }

      const data = await res.json();
      setJobRef(data.job_id || '');
      setState('COMPLETE');
    } catch (err: any) {
      setErrorMsg(err.message || 'Network error');
      setState('ERROR');
    }
  };

  return (
    <div className="container">
      <header>
        <h1>Smart Print</h1>
        <p>Campus Kiosk</p>
      </header>

      <main>
        {state === 'IDLE' && (
          <div className="card">
            <p>Select a PDF or Office document to print.</p>
            <button className="primary-btn" onClick={() => fileInputRef.current?.click()}>
              Choose File
            </button>
            <input
              type="file"
              ref={fileInputRef}
              accept=".pdf,.docx,.pptx,.xlsx"
              style={{ display: 'none' }}
              onChange={handleFileChange}
            />
          </div>
        )}

        {state === 'FILE_SELECTED' && file && (
          <div className="card">
            <p className="filename">📄 {file.name}</p>
            <p className="filesize">{(file.size / 1024 / 1024).toFixed(2)} MB</p>
            <div className="actions">
              <button className="secondary-btn" onClick={() => setState('IDLE')}>Cancel</button>
              <button className="primary-btn" onClick={handleUpload}>Upload</button>
            </div>
          </div>
        )}

        {state === 'UPLOADING' && (
          <div className="card loading-card">
            <div className="spinner"></div>
            <p className="loading-text">Uploading document…</p>
          </div>
        )}

        {state === 'COMPLETE' && (
          <div className="card success-card">
            <h2>✅ Upload Complete</h2>
            {jobRef && <p className="note">Job: {jobRef}</p>}
            <p>Look at the kiosk screen to pay and print.</p>
            <p className="note">You will now be disconnected from Wi-Fi so you can use UPI.</p>
          </div>
        )}

        {state === 'ERROR' && (
          <div className="card error-card">
            <h2>❌ Upload Failed</h2>
            <p>{errorMsg}</p>
            <button className="primary-btn" onClick={() => setState('IDLE')}>Try Again</button>
          </div>
        )}
      </main>
    </div>
  );
}

export default App;
