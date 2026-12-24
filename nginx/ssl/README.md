# SSL Certificates for Nginx (Origin TLS)

This directory stores TLS certificates mounted by host Nginx when terminating HTTPS behind Cloudflare.

## Recommended Mode: Full (Strict)

Atoman uses Cloudflare **Full (Strict)** SSL/TLS with HTTPS enabled on both Cloudflare's edge and the origin Nginx server (`TLSv1.2` / `TLSv1.3`).

### Files Used by Host Nginx

Production configs under `/etc/nginx/conf.d/api.atoman.org.conf` (tracked at `nginx/api.atoman.org.conf`) expect:

- `/etc/nginx/ssl/api.atoman.org.pem` — Cloudflare Origin Certificate (or Let's Encrypt fullchain)
- `/etc/nginx/ssl/api.atoman.org.key` — Matching private key (`chmod 600`)

After updating certificates or Nginx config files, always validate and reload:

```bash
nginx -t && systemctl reload nginx
```

## Security Notes

- Never commit certificate or private key files to git (`nginx/ssl/*` except this `README.md` is gitignored).
- Do not use Cloudflare **Flexible SSL** in production; it sends origin traffic over unencrypted HTTP and disables end-to-end TLS verification.
