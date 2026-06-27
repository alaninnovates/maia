import { ChatProviders } from "./providers";

// Static website mode no longer pre-generates demo thread pages.
// When NEXT_PUBLIC_STATIC_WEBSITE_ONLY=true the app runs without a
// backend, but pre-rendered demo data has been removed.
export function generateStaticParams() {
  return [];
}

export default function ChatLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  return <ChatProviders>{children}</ChatProviders>;
}
