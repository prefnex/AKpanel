import PageHeader from '@/components/app/PageHeader';
import CloudflareManager from '@/components/cloudflare/CloudflareManager';

/** ClientCloudflarePage: the account's domains on Cloudflare. */
export default function ClientCloudflarePage() {
  return (
    <div className="space-y-6">
      <PageHeader
        title="Cloudflare"
        description="Put your domains behind Cloudflare with one click: the server's IP is hidden, Cloudflare caches and protects the sites, and HTTPS is set up to match the server's certificate."
      />
      <CloudflareManager base="/api/client/cloudflare" zoneURL="/api/client/cloudflare/zone" />
    </div>
  );
}
