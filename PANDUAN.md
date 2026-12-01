# Panduan Lengkap AgentCollab

Panduan ini menjelaskan cara menjalankan, mengembangkan, dan mempublikasikan
AgentCollab. Untuk ringkasan cepat lihat `README.md`; untuk alasan desain lihat
`docs/ARCHITECTURE.md`.

---

## 1. Apa yang dibangun

AgentCollab adalah satu layanan yang berisi empat peran sekaligus:

| Peran | Penjelasan |
| --- | --- |
| Server kolaborasi | Satu sumber kebenaran untuk tugas, kunci resource, konteks, dan keputusan bersama. |
| MCP Server | 37 tool dan 2 resource lewat protokol MCP resmi (streamable HTTP dan stdio). |
| Dashboard admin | React + TypeScript, data nyata dari PostgreSQL, pembaruan real-time lewat SSE. |
| Infrastruktur anti-konflik | Lease dengan fencing token, klaim tugas atomik, versi konteks, dan pencatatan konflik. |

Semua agen AI — dari provider apa pun — memakai jalur yang sama: daftar agen,
ambil tugas, kunci resource, tulis dengan token, catat konteks.

---

## 2. Prasyarat

| Kebutuhan | Versi | Catatan |
| --- | --- | --- |
| Go | 1.26+ | `go.mod` memakai `go 1.26.0` |
| Node.js | 22+ | untuk membangun dashboard |
| PostgreSQL | 13+ | PostgreSQL 15/17 diuji |
| Redis | 6+ | dipakai untuk lease dan event |
| Docker + Compose | opsional | jalur termudah untuk produksi |

Cek cepat:

```bash
go version && node --version && docker --version
```

---

## 3. Menjalankan dengan Docker (disarankan)

```bash
git clone https://github.com/<anda>/agentcollab.git
cd agentcollab
cp .env.example .env
```

Buka `.env` dan ganti minimal dua nilai:

```bash
POSTGRES_PASSWORD=$(openssl rand -base64 32)
REDIS_PASSWORD=$(openssl rand -base64 32)
```

Untuk domain sungguhan isi juga:

```bash
AC_DOMAIN=collab.contoh.com
AC_PUBLIC_URL=https://collab.contoh.com
AC_SECURE_COOKIES=true
ACME_EMAIL=ops@contoh.com
```

Lalu:

```bash
docker compose up -d --build
docker compose logs -f agentcollab
```

Buka `http://localhost` (atau domain Anda). Karena database belum punya catatan
instalasi, yang muncul adalah **wizard instalasi**, bukan halaman login.

### Langkah wizard

1. **Welcome** — klik *Get started*, sesi setup dikunci ke browser ini.
2. **Requirements** — cek langsung PostgreSQL, Redis, migrasi, izin DB, storage.
3. **Database** — tempel connection URL, klik *Test connection*.
4. **Redis** — sama; isi `redis://:PASSWORD@redis:6379/0` untuk Docker.
5. **Administrator** — akun pertama, minimal 12 karakter, otomatis Super Admin.
6. **Organization** — organisasi dan workspace pertama.
7. **Application** — nama aplikasi, URL publik, timezone, TTL lock, sesi.
8. **Complete** — endpoint instalasi terkunci permanen, lanjut ke login.

> Bila nilai koneksi berubah, wizard menampilkan *restart required*. Jalankan
> `docker compose restart agentcollab`, lalu lanjutkan.

### Instalasi otomatis tanpa mengisi apa pun (unattended)

Cukup satu variabel, dan boot pertama langsung membuat akun administrator:

```bash
AC_SETUP_AUTO=true docker compose up -d
```

Yang terjadi otomatis:

| Hal | Nilai bawaan |
| --- | --- |
| Username | `admin` |
| Email | `admin@<host>.invalid` — domain reservasi, tidak bisa menerima email |
| Password | 24 karakter acak tanpa huruf ambigu (`0/O/1/l/I`) |

Password ditampilkan **sekali** di log boot dan ditulis ke
`$AC_DATA_DIR/bootstrap-credentials.json` (mode 0600):

```bash
docker compose logs agentcollab | grep "credentials generated"
# {"level":"WARN","msg":"administrator credentials generated …",
#  "username":"admin","email":"admin@…invalid","password":"…","login_url":"…"}
```

Ambil password itu, login, lalu ganti melalui **Settings → Change password**.
Setelah login pertama, hapus file tersebut.

Ingin menentukan sendiri? Isi salah satu (sisanya tetap di-generate):

```bash
AC_SETUP_AUTO=true \
AC_SETUP_ADMIN_USERNAME=ops \
AC_SETUP_ADMIN_EMAIL=ops@contoh.com \
AC_SETUP_ADMIN_PASSWORD='passphrase-panjang-acak' \
AC_SETUP_ORG_NAME='Acme' AC_SETUP_ORG_SLUG=acme \
docker compose up -d
```

Instalasi hanya berjalan sekali. Restart akan mencatat
`automatic setup skipped: installation already completed` dan **tidak** membuat
admin baru atau mereset password. Bila Anda memakai platform (Coolify), pastikan
`AC_SETUP_AUTO=true` ada di Environment Variables sebelum deploy pertama.

### CLI headless

```bash
agentcollab setup      # interaktif, password dibaca tanpa echo
agentcollab status     # status instalasi, migrasi, probe dependensi
agentcollab migrate    # terapkan migrasi yang tertunda, lalu keluar
agentcollab mcp stdio  # jembatan MCP stdio untuk klien lokal
agentcollab version
```

---

## 4. Menjalankan untuk pengembangan

### 4.1 Siapkan database lokal

```bash
psql -U postgres -c "CREATE ROLE agentcollab LOGIN PASSWORD 'ac_local_dev_pw';"
psql -U postgres -c "CREATE DATABASE agentcollab OWNER agentcollab;"
psql -U postgres -c "CREATE DATABASE agentcollab_test OWNER agentcollab;"
```

`agentcollab_test` dipakai oleh test integrasi; setiap test membuat schema
sementara sendiri dan menghapusnya setelah selesai.

Redis lokal: `redis-server --daemonize yes` atau lewat Docker
`docker run -d -p 6379:6379 redis:7-alpine`.

### 4.2 Jalankan server

```bash
cp .env.example .env        # sesuaikan AC_DATABASE_URL
make build                  # bangun dashboard + server
make run                    # API di :8080
```

Tanpa Makefile:

```bash
go run ./cmd/server serve
```

### 4.3 UI dengan hot reload

```bash
cd frontend
npm install
npm run dev        # http://localhost:5173, proxy /api dan /mcp ke :8080
```

Buka `http://localhost:5173` lalu selesaikan wizard di sana.

### 4.4 Perintah harian

| Perintah | Fungsi |
| --- | --- |
| `make build` | Bangun dashboard dan binary server |
| `make run` | Jalankan server dengan DB lokal |
| `make test` | Unit test + race detector |
| `make test-integration` | Test konkurensi dengan PostgreSQL/Redis nyata |
| `make lint` | `go vet` + typecheck frontend |
| `make migrate` | Terapkan migrasi tertunda |
| `make up` / `make down` | Stack Docker |

---

## 5. Test

```bash
go test -race ./internal/...          # unit test
go test -race ./tests/integration/... # 16 test konkurensi/otorisasi
```

Test integrasi otomatis *skip* jika variabel ini tidak diset:

```bash
export AC_TEST_DATABASE_URL='postgres://agentcollab:ac_local_dev_pw@127.0.0.1:5432/agentcollab_test?sslmode=disable'
export AC_TEST_REDIS_URL='redis://127.0.0.1:6379/1'
go test -race -count=1 ./tests/integration/...
```

Yang dijamin test tersebut: dua agen tidak bisa mengklaim satu tugas, dua agen
tidak bisa memegang satu lock eksklusif, shared lock memblokir penulis, lease
kedaluwarsa tidak bisa menulis, fencing token lama ditolak, konflik versi
terdeteksi, akses lintas workspace ditolak, instalasi paralel hanya menghasilkan
satu administrator, dan event duplikat tidak diproses dua kali.

> **Windows:** `-race` butuh cgo. Jika `gcc` tidak ada, install MinGW lalu
> `set CGO_ENABLED=1 CC=C:\path\to\gcc.exe`. Di Linux/macOS tidak perlu apa pun.

---

## 6. Menghubungkan agen AI

1. Buka **Agents → Register agent**, isi nama dan provider.
2. Salin `api_key` (`ac_agent_…`) — hanya ditampilkan sekali.
3. Simpan di secret store runtime agen, bukan di repository.

### MCP streamable HTTP

```json
{
  "mcpServers": {
    "agentcollab": {
      "type": "http",
      "url": "https://collab.contoh.com/mcp",
      "headers": { "Authorization": "Bearer ac_agent_<prefix>_<secret>" }
    }
  }
}
```

### MCP stdio

```json
{
  "mcpServers": {
    "agentcollab": {
      "command": "agentcollab",
      "args": ["mcp", "stdio"],
      "env": { "AC_AGENT_API_KEY": "ac_agent_<prefix>_<secret>" }
    }
  }
}
```

Identitas agen **selalu** diambil dari kunci, bukan dari argumen tool. Kontrak
kerja lengkap (klaim tugas, lock, fencing token, konflik) ada di
`docs/AGENT_INTEGRATION.md`.

---

## 7. Publikasi ke GitHub

### 7.1 Rapikan dulu

```bash
make test
make lint
git status            # pastikan .env, data/, node_modules, bin/ tidak ikut
```

`.gitignore` sudah mengecualikan: `bin/`, `frontend/dist/`,
`frontend/node_modules/`, `data/`, `.env`, `.tools/`, dan file kredensial hasil
uji. `.env.example` sengaja di-commit sebagai template.

### 7.2 Inisialisasi repository

```bash
git init -b main
git add .
git commit -m "feat: AgentCollab multi-agent collaboration server, MCP server and dashboard"
```

### 7.3 Buat repository GitHub lalu push

Lewat GitHub CLI:

```bash
gh repo create agentcollab --public --source=. --remote=origin --push
```

Atau manual: buat repository kosong di GitHub (tanpa README/LICENSE, karena
keduanya sudah ada di repo ini), lalu:

```bash
git remote add origin https://github.com/<username>/agentcollab.git
git push -u origin main
```

### 7.4 Setelah push

- **About**: isi deskripsi singkat dan topic
  `mcp ai-agents golang react postgresql redis multi-agent distributed-locks`.
- **Releases**: buat tag `v1.0.0` → `git tag v1.0.0 && git push --tags`.
- **Security**: aktifkan *Private vulnerability reporting* dan *Dependabot alerts*.
- **Actions**: workflow `.github/workflows/ci.yml` otomatis berjalan
  (build Go, vet, unit test, build frontend, typecheck).
- **Branch protection** (opsional, disarankan): wajibkan CI lulus sebelum merge
  ke `main`.

### 7.5 Sebelum benar-benar publik — cek sekali lagi

```bash
grep -rIn --exclude-dir=.git --exclude-dir=node_modules --exclude-dir=bin \
  -E "(BEGIN (RSA|OPENSSH) PRIVATE KEY|AKIA[0-9A-Z]{16}|ghp_|sk-[A-Za-z0-9]{20,})" .
```

Tidak boleh ada output. Repo ini tidak menyimpan kredensial: koneksi database di
contoh memakai nilai placeholder, dan semua rahasia runtime dibaca dari
environment.

---

## 7b. Deploy lewat Coolify (PaaS)

Coolify memakai Traefik sendiri, jadi **jangan** memakai `docker-compose.yml`
root: file itu menjalankan Caddy dan membuka port 80/443 yang bentrok dengan
Traefik. Gunakan `docker-compose.coolify.yml`.

Langkah:

1. Di Coolify: **+ New → Public Repository**, masukkan
   `https://github.com/<anda>/agentcollab`.
2. Build strategy: **Compose**.
3. **Base Directory**: `/`
4. **Docker Compose Location**: `/docker-compose.coolify.yml`
5. **Domains → Add domain**, pilih service `agentcollab`, isi
   `https://collab.contoh.com:8080` (angka 8080 = port internal container).
6. **Deploy**, lalu buka domain untuk menyelesaikan wizard.

Coolify otomatis membuat `SERVICE_PASSWORD_64_POSTGRESDB`,
`SERVICE_PASSWORD_REDISDB`, dan `SERVICE_URL_AGENTCOLLAB_8080`; compose sudah
memasangnya ke `AC_DATABASE_URL`, `AC_REDIS_URL`, `AC_PUBLIC_URL`, dan
`AC_CORS_ORIGINS`.

Bila memakai hostname lain, timpa `AC_PUBLIC_URL` dan `AC_CORS_ORIGINS` di tab
Environment Variables. Biarkan `AC_SECURE_COOKIES=true` karena TLS diakhiri
Traefik.

> **Penting soal build:** `frontend/dist` tidak di-commit (gitignored). Dockerfile
> membangun dashboard di stage sendiri lalu menyalinnya dari stage itu. Jangan
> menambahkan `COPY frontend/dist` — itulah penyebab deploy pertama gagal.
> Job CI **Container build** menjaga agar kesalahan ini tidak terulang.

---

## 8. Deploy ke produksi (VPS)

Lihat `deployments/README.md` untuk detail. Ringkasnya:

1. Pasang Docker di VPS, arahkan DNS ke IP VPS.
2. `git clone`, `cp .env.example .env`, isi password acak dan domain.
3. `docker compose up -d --build`.
4. Buka domain, selesaikan wizard, login.
5. Verifikasi:

```bash
curl -fsS https://collab.contoh.com/api/v1/health
curl -fsS https://collab.contoh.com/api/v1/ready
```

Hanya Caddy yang membuka port 80/443. PostgreSQL dan Redis berada di jaringan
internal tanpa binding host.

### Skala lebih dari satu instance

Server bersifat stateless kecuali koneksi pool-nya: jalankan beberapa replika di
belakang load balancer, semuanya menunjuk PostgreSQL dan Redis yang sama.
Jangan menjalankan lebih dari satu wizard instalasi — selesaikan instalasi
sebelum scale-out.

---

## 9. Keamanan yang perlu Anda putuskan saat deploy

| Setelan | Nilai produksi | Alasan |
| --- | --- | --- |
| `AC_SECURE_COOKIES` | `true` | Cookie sesi hanya lewat HTTPS |
| `AC_CORS_ORIGINS` | hanya origin dashboard | Cegah origin asing memanggil API |
| `AC_PUBLIC_URL` | URL eksternal asli | Dipakai pada konfigurasi MCP |
| `AC_SETUP_*` | dihapus setelah instalasi | Jangan biarkan jalur instalasi otomatis |
| Port DB/Redis | tidak dipublikasikan | Isolasi jaringan |

Fitur keamanan yang sudah aktif: Argon2id, cookie HttpOnly + CSRF double-submit,
API key disimpan sebagai hash, isolasi workspace pada setiap query, RBAC untuk
user dan agen, rate limit login/setup, audit log, serta header keamanan + CSP.

---

## 10. Pemecahan masalah

| Gejala | Penyebab | Solusi |
| --- | --- | --- |
| Wizard muncul padahal DB sudah terisi | Koneksi menunjuk database lain, atau `installation_state` dihapus | `agentcollab status` |
| `/api/v1/ready` tetap 503 | Redis tidak terjangkau | Cek `docker compose logs redis`, cek password di `AC_REDIS_URL` |
| Agen mendapat `RESOURCE_LOCKED` terus | Lease pemilik lama belum kedaluwarsa | Tunggu TTL, atau *Force release* di halaman Active Locks (tercatat di audit) |
| `STALE_FENCING_TOKEN` | Lease agen digantikan pemilik baru | Ambil lock lagi dan baca ulang resource — ini proteksi bekerja |
| `VERSION_CONFLICT` | Resource berubah sejak dibaca | Baca ulang, rebase perubahan, ulangi |
| Build dashboard gagal di Windows | File terkunci saat server menyajikan `dist/` | Hentikan server dulu, lalu `npm run build` |
| `-race` gagal: cgo required | Tidak ada compiler C | Install gcc/MinGW, set `CGO_ENABLED=1` dan `CC` |

---

## 11. Struktur repository

```
cmd/server            server, CLI setup/status/migrate, jembatan MCP stdio
internal/auth         Argon2id, sesi, API key, RBAC
internal/agent        registri agen dan kredensial
internal/workspace    organisasi, workspace, keanggotaan
internal/task         mesin koordinasi dan state machine
internal/locking      lock terdistribusi, lease, fencing, batas tulis
internal/ctxstore     konteks bersama dan registri keputusan
internal/messaging    pesan workspace dan notifikasi
internal/conflict     deteksi, resolusi, eskalasi
internal/event        outbox transaksional dan fan-out Redis
internal/setup        wizard instalasi dan pengaturan
internal/httpapi      REST API, middleware, SSE, hosting SPA
internal/mcpserver    tool, resource, dan transport MCP
internal/dashboard    agregat untuk UI
internal/database     pool pgx dan migrasi berversi
internal/redisx       klien Redis dan skrip Lua untuk lock
frontend              dashboard React + TypeScript + Tailwind
tests/integration     test konkurensi dan otorisasi
deployments           catatan deploy produksi
docs                  arsitektur, API, panduan integrasi agen
scripts/preflight.sh  pemeriksaan sebelum deploy
```

---

## 12. Lisensi dan kontribusi

MIT — lihat `LICENSE`. Kontribusi: buka issue untuk bug/ide, lalu pull request
ke `main`; CI harus hijau. Untuk perubahan perilaku locking atau otorisasi,
sertakan test konkurensi yang membuktikan invariannya.