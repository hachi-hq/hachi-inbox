// Billing (task #334, 2026-12-04): an owner buys Plus, Pro or Max (plans.ts PLAN_PRICE_USD) with Stripe Checkout on the
// web, and changes or cancels it in Stripe's own customer portal. Stripe tells the cloud what happened (its webhook,
// BILLING_WEBHOOK_PATH), and the cloud keeps the plan that came of it as a paid one (account_plans, source "paid"). On for a
// deployment only when its Stripe key, webhook secret and three prices are all set (cloud billing.ts billingConfig); off,
// the pages say "Upgrades coming soon" as before (task #327). Web only: the iPhone app shows nothing of buying (App Review
// 3.1.1), so it never asks. Task #334 (2026-12-05, paying for Max: "I cannot downgrade from here?"): one that pays
// switches plan from the same plans menu (billingChange), on Stripe's own page that confirms it.
// Task #431 (2026-12-09:#420 3a4f924a): two plans are sold, Free and Plus. Pro and Max are sold no
// more (BUY_PLANS: Plus only); an account already on one keeps it, and its subscription renews and changes as before
// (PAID_PLANS: the prices Stripe still has). A first Plus starts with a free month (TRIAL_DAYS), the card asked up front.
import { PLANS } from "./plans.ts";
import { boolean, enumOf, integer, object, optional, string, type Infer } from "./schema.ts";

/** The plans Stripe has a price for: what an account's subscription may be (Free is no purchase). */
export const PAID_PLANS = ["plus", "pro", "max"] as const;
export type PaidPlan = (typeof PAID_PLANS)[number];
/** Task #431: the plans one can buy now (Checkout, and a change of plan up). Plus only. */
export const BUY_PLANS = ["plus"] as const;
export type BuyPlan = (typeof BUY_PLANS)[number];
/**
 * Task #431 (2026-12-09: "we will give everyone a month of plus free trial ... ofc ppl need to add their cards"): the
 * days a first subscription is free (Stripe's trial; the card is asked at Checkout all the same, and it renews at Plus's
 * price unless cancelled). One per account: an account that subscribed before (trial or paid) gets none.
 */
export const TRIAL_DAYS = 30;

/**
 * GET API_ROUTES.billing: `on`, buying is set up on this deployment; `subscribed`, the account has a subscription at
 * Stripe that is not over (then the page offers Manage plan, Stripe's portal, instead of the plans). /api/me says nothing
 * of it: pages and iPhone apps from before read /api/me strictly. `trialDays` (task #431): the free days Checkout gives this
 * account (absent: none, it subscribed before or billing is off).
 */
export const billingView = object({ on: boolean(), subscribed: boolean(), trialDays: optional(integer({ min: 1, max: 90 })) });
export type BillingView = Infer<typeof billingView>;

/**
 * Where Stripe Checkout sends the owner back (task #340): "setup", the first run at / (an account with no inbox yet, which
 * bought from the first screen or from hachi.im's plan buttons: its cloud inbox then starts there by itself); none, Settings > Account.
 */
export const CHECKOUT_BACKS = ["setup"] as const;
export type CheckoutBack = (typeof CHECKOUT_BACKS)[number];

/** Task #431: the look the page that buys is in, for Stripe's own page to open in it (light or dark). */
export const CHECKOUT_LOOKS = ["light", "dark"] as const;
export type CheckoutLook = (typeof CHECKOUT_LOOKS)[number];

/**
 * POST API_ROUTES.billingCheckout: the plan to buy, and where to come back to (task #340: none, Settings > Account); task
 * #431, `look`: the page's own (light or dark), Stripe's page in Hachi's colours for it (absent: light).
 */
export const billingCheckoutBody = object({ plan: enumOf(BUY_PLANS), back: optional(enumOf(CHECKOUT_BACKS)), look: optional(enumOf(CHECKOUT_LOOKS)) });

/** POST API_ROUTES.billingChange (task #334): the plan an account that pays switches to; Free ends its subscription. */
export const billingChangeBody = object({ plan: enumOf(PLANS) });

/** What billingCheckout, billingChange and billingPortal answer: Stripe's page to go to (the same tab). Stripe's own https address. */
export const billingRedirect = object({ url: string({ min: 12, max: 2048, pattern: /^https:\/\/[^\s]+$/ }) });
export type BillingRedirect = Infer<typeof billingRedirect>;

/** Where Stripe sends its events (no session: its Stripe-Signature header is checked). Outside /api: the owner's API needs a session. */
export const BILLING_WEBHOOK_PATH = "/webhooks/stripe";

/**
 * The query Checkout's success address adds to Settings > Account (`?billing=done`), and a plan change's once Stripe has
 * confirmed it: back from Stripe, the page reads the plan again a few times.
 */
export const BILLING_DONE_PARAM = "billing";
/** Task #340: the plan picked on hachi.im, in the app's address its buttons open (app.hachi.im/?plan=plus): free, plus, pro or max. */
export const PICK_PLAN_PARAM = "plan";
export const BILLING_DONE_VALUE = "done";
