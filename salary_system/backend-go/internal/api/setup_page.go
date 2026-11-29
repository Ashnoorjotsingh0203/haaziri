package api

const setupHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <title>Haaziri — Connect Supabase Database</title>
  <link rel="icon" type="image/svg+xml" href="/assets/favicon.svg">
  <link rel="icon" type="image/png" sizes="32x32" href="/assets/favicon-32x32.png">
  <link rel="shortcut icon" href="/assets/favicon.ico">
  <style>
    * { box-sizing: border-box; }
    body { margin: 0; font-family: system-ui, -apple-system, sans-serif; background: #F7F8FA; color: #111827; padding: 32px 16px; }
    .card { max-width: 640px; margin: 0 auto; background: #fff; border: 1px solid #D8DEE8; border-radius: 10px; padding: 28px; box-shadow: 0 4px 16px rgba(17,24,39,0.06); }
    h1 { margin: 0 0 6px; font-size: 22px; color: #1F3A5F; }
    p.lead { margin: 0 0 20px; color: #4B5563; font-size: 14px; line-height: 1.5; }
    .badge { display: inline-block; padding: 4px 10px; border-radius: 999px; font-size: 12px; font-weight: 600; margin-bottom: 16px; }
    .badge-ok { background: #ECFDF5; color: #15803D; }
    .badge-warn { background: #FFF2CC; color: #92400E; }
    label { display: block; font-weight: 600; font-size: 13px; margin: 16px 0 6px; color: #1F2937; }
    .hint { font-size: 12px; color: #6B7280; margin: 0 0 6px; line-height: 1.45; }
    input { width: 100%; padding: 10px 12px; border: 1px solid #B8C2D1; border-radius: 6px; font-family: ui-monospace, monospace; font-size: 13px; }
    input:focus { outline: 2px solid #1F3A5F; border-color: #1F3A5F; }
    .row { display: flex; gap: 10px; margin-top: 22px; align-items: center; }
    button { background: #1F3A5F; color: #fff; border: 0; border-radius: 6px; padding: 11px 18px; font-weight: 600; font-size: 14px; cursor: pointer; }
    button:hover { background: #162B47; }
    button:disabled { opacity: 0.6; cursor: wait; }
    a.btn-link { color: #1F3A5F; font-size: 14px; font-weight: 500; text-decoration: none; padding: 10px 14px; }
    #status-box { margin-top: 16px; padding: 12px; border-radius: 6px; font-size: 13px; display: none; }
    .ok { background: #ECFDF5; border: 1px solid #A7F3D0; color: #065F46; }
    .err { background: #FEE2E2; border: 1px solid #FECACA; color: #991B1B; }
  </style>
</head>
<body>
  <div class="card">
    <div id="mode-badge" class="badge badge-warn">Checking connection...</div>
    <h1>Connect Haaziri to Supabase</h1>
    <p class="lead">Paste your two private Supabase credentials below and click <strong>Connect &amp; Verify</strong>. The Go backend will automatically save them locally and set up your database.</p>

    <label for="supabase_url">1. Supabase Project URL</label>
    <p class="hint">Already detected for your project (keep as-is unless changing projects).</p>
    <input id="supabase_url" type="url" placeholder="https://your-project.supabase.co">

    <label for="database_url">2. Database Connection String (Session Pooler)</label>
    <p class="hint">In Supabase: click <strong>Connect</strong> at the top &rarr; switch Method to <strong>Session pooler</strong> &rarr; copy the link and replace <code>[YOUR-PASSWORD]</code> with your database password.</p>
    <input id="database_url" type="password" placeholder="postgresql://postgres.xxxx:YOUR_PASSWORD@aws-0-ap-south-1.pooler.supabase.com:5432/postgres">

    <label for="secret_key">3. Supabase Secret Key (for Logo Uploads)</label>
    <p class="hint">In Supabase: <strong>Project Settings &rarr; API Keys</strong> &rarr; reveal &amp; copy your <strong>Secret key</strong> (or legacy <code>service_role</code> key).</p>
    <input id="secret_key" type="password" placeholder="sb_secret_... or eyJ...">

    <div class="row">
      <button id="btn-save" onclick="connectSupabase()">Connect &amp; Verify Supabase</button>
      <a class="btn-link" href="/dashboard">Open Dashboard &rarr;</a>
    </div>
    <div id="status-box"></div>
  </div>
  <script>
    async function loadStatus() {
      const res = await fetch('/api/setup/status');
      if (!res.ok) return;
      const d = await res.json();
      document.getElementById('supabase_url').value = d.supabase_url || '';
      const b = document.getElementById('mode-badge');
      if (d.database_connected) {
        b.className = 'badge badge-ok';
        b.textContent = 'Connected to Supabase PostgreSQL';
      } else {
        b.className = 'badge badge-warn';
        b.textContent = 'Local demo mode — paste credentials below to connect Supabase';
      }
    }
    async function connectSupabase() {
      const btn = document.getElementById('btn-save');
      const box = document.getElementById('status-box');
      btn.disabled = true;
      box.style.display = 'none';
      try {
        const res = await fetch('/api/setup/connect', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            supabase_url: document.getElementById('supabase_url').value.trim(),
            database_url: document.getElementById('database_url').value.trim(),
            secret_key: document.getElementById('secret_key').value.trim()
          })
        });
        const d = await res.json();
        box.style.display = 'block';
        if (res.ok && d.success) {
          box.className = 'ok';
          box.textContent = 'Connected to Supabase PostgreSQL successfully! Opening dashboard...';
          setTimeout(() => { window.location.href = '/dashboard'; }, 1200);
        } else {
          box.className = 'err';
          box.textContent = d.error || 'Could not connect. Check your password and Session Pooler link.';
        }
      } catch (e) {
        box.style.display = 'block';
        box.className = 'err';
        box.textContent = 'Network error: ' + e.message;
      } finally {
        btn.disabled = false;
      }
    }
    loadStatus();
  </script>
</body>
</html>`
