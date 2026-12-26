import { Seo } from '@/lib/seo';
import { useLenis } from '../useLenis';
import { MarketingBackground } from '../MarketingBackground';
import { MarketingNav } from '../MarketingNav';
import { Strand } from '../Strand';
import { Footer } from '../Footer';
import { LampStrand } from '@/ui/LaneGround';
import { Hero } from '../sections/Hero';
import { Problem } from '../sections/Problem';
import { Autopilot } from '../sections/Autopilot';
import { Voice } from '../sections/Voice';
import { Languages } from '../sections/Languages';
import { OrderJourney } from '../sections/OrderJourney';
import { StorefrontPreview } from '../sections/StorefrontPreview';
import { ServicesTeaser } from '../sections/ServiceChat';
import { FeaturesBento } from '../sections/FeaturesBento';
import { RtoCalculator } from '../sections/RtoCalculator';
import { Pricing } from '../sections/Pricing';
import { Testimonials } from '../sections/Testimonials';
import { Guides } from '../sections/TrustAndGuides';
import { FinalCta } from '../sections/FinalCta';

// title and description match what the server injects for crawlers (internal/web);
// the schema.org graph comes from there too, built from the live plans and FAQs
export default function HomePage() {
  useLenis();
  return (
    <div className="grain relative">
      <Seo
        title="Online Store, Orders & AI Replies for Instagram & WhatsApp | CartHedge"
        description="Your own online store, every order on one board, COD checks, GST invoices and sales reports, with AI that answers your Instagram and WhatsApp DMs. 14 days free."
        path="/"
      />
      <MarketingBackground />
      {/* the strand the app hangs over every working surface, strung across the top of the page;
          clipped sideways only, so the end lamps' glow never widens a phone screen */}
      <div aria-hidden className="pointer-events-none absolute inset-x-0 top-0 z-10 h-14 overflow-x-clip">
        <LampStrand />
      </div>
      <MarketingNav />
      <Strand />
      <main>
        <Hero />
        <Problem />
        <Autopilot />
        <OrderJourney />
        <StorefrontPreview />
        <FeaturesBento />
        <Voice />
        <Languages />
        <ServicesTeaser />
        <RtoCalculator />
        <Pricing />
        <Testimonials />
        <Guides />
        <FinalCta />
      </main>
      <Footer />
    </div>
  );
}
