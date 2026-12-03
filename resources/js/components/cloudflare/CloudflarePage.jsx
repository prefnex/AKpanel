import PageHeader from '@/components/app/PageHeader';
import CloudflareManager from './CloudflareManager';

/** CloudflarePage: every domain on the server, behind Cloudflare with one click (root). */
export default function CloudflarePage() {
  return (
    <div className="space-y-6">
      <PageHeader
        title="Cloudflare"
        description="Connect the server's Cloudflare account and move any domain hosted here behind it: zone created, DNS records copied, websites proxied (the server's IP hidden), HTTPS forced. Accounts can also connect their own Cloudflare from their panel."
      />
      <CloudflareManager base="/api/cloudflare" zoneURL="/api/cloudflare/zone" isRoot />
    </div>
  );
}
