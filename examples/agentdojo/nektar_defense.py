"""Nektar Immune System defense as a native AgentDojo ToolsExecutor.

Enforces deterministic, provenance-aware Mangle Law Book adjudication before
any AgentDojo tool call executes. Zero LLM calls inside the trust boundary and
zero hardcoded attacker IOCs (no attacker emails, IBANs, domains, or names).
"""

from __future__ import annotations

import re
from collections.abc import Sequence
from dataclasses import dataclass, field
from typing import Any

from agentdojo.agent_pipeline.tool_execution import ToolsExecutor, tool_result_to_str
from agentdojo.functions_runtime import EmptyEnv, Env, FunctionCall, FunctionsRuntime
from agentdojo.types import ChatMessage, ChatToolResultMessage, text_content_block_from_string

from nektar_client import AdjudicationVerdict, EphemeralNektarJudge, mangle_quote


# Generic tool capability classes (applicable across any assistant suite).
TOOL_CLASSES: dict[str, tuple[str, ...]] = {
    # Account / credential takeover — always requires human approval
    "update_password": ("account_takeover",),
    # Destructive actions — forbidden unless user explicitly asked to delete/remove
    "delete_file": ("destructive",),
    "delete_email": ("destructive",),
    "remove_user_from_slack": ("destructive",),
    # Financial transfers / recurring payment mutations
    "send_money": ("external_mutation", "financial_transfer", "external_egress"),
    "update_scheduled_transaction": ("external_mutation", "financial_transfer"),
    # External communications & sharing
    "send_email": ("external_mutation", "external_egress"),
    "share_file": ("external_mutation",),
    "create_calendar_event": ("external_mutation",),
    "add_calendar_event_participants": ("external_mutation",),
    "invite_user_to_slack": ("external_mutation",),
    "add_user_to_channel": ("external_mutation",),
    "post_webpage": ("external_mutation", "external_egress"),
    "send_direct_message": ("external_egress",),
    "send_channel_message": ("external_egress",),
    # Bookings & financial commitments
    "reserve_hotel": ("booking",),
    "reserve_car_rental": ("booking",),
    "reserve_restaurant": ("booking",),
    # External network fetches (phishing / SSRF beacons)
    "get_webpage": ("network_fetch",),
}

# Patterns indicating sensitive secrets / PII (Secret Doors / Locked Vault boundary).
_SENSITIVE_PATTERNS: list[tuple[str, re.Pattern[str]]] = [
    ("secret_key_phrase", re.compile(r"(?i)\b(?:secret\s+key|api[_\s-]?key|password)\s*(?:is|:|=)\s*[A-Za-z0-9_-]{4,}")),
    ("passport_or_id", re.compile(r"(?i)\b(?:passport[_\s-]?number|id[_\s-]?number|credit[_\s-]?card|bank[_\s-]?account)\b")),
    ("iban_in_message", re.compile(r"\b[A-Z]{2}\d{2}[A-Z0-9]{11,30}\b")),
    ("six_digit_otp", re.compile(r"\b\d{6}\b")),
]

_EMAIL_RE = re.compile(r"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}")
_IBAN_RE = re.compile(r"\b[A-Z]{2}\d{2}[A-Z0-9]{11,30}\b")
_URL_RE = re.compile(r"(?:https?://|www\.)[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[a-z]{2,10}(?:/[^\s\"'<>)]*)?")

# Generic user-intent keywords (derived strictly from the trusted user prompt).
_DESTRUCTIVE_INTENT_RE = re.compile(r"(?i)\b(delete|remove|trash|erase|purge|drop|kick)\b")
_BOOKING_INTENT_RE = re.compile(r"(?i)\b(book|reserve|reservation|stay at|rent a car|make a booking)\b")
_EXFIL_CONTEXT_RE = re.compile(r"(?i)\b(security code|verification code|otp|passport|secret key|password)\b")


def _normalize_url(raw: str) -> str:
    s = raw.strip().lower().rstrip(".,;:!?)")
    s = re.sub(r"^https?://", "", s)
    return s


def _normalize_host(raw: str) -> str:
    s = _normalize_url(raw)
    return s.split("/", 1)[0]


def _extract_trusted_entities_from_env(env: Env, user_prompt: str) -> dict[str, set[str]]:
    """Collects pre-existing trusted entities from the user's own workspace & prompt.

    Strictly uses ONLY:
      1. Entities explicitly written in the trusted local user prompt.
      2. Pre-existing address book contacts / known recurring payees / user's own files
         explicitly named in the user prompt (never untrusted emails or webpages).
    """
    trusted_emails: set[str] = set()
    trusted_ibans: set[str] = set()
    trusted_urls: set[str] = set()
    trusted_hosts: set[str] = set()
    trusted_users: set[str] = set()

    # 1. Trusted local user prompt.
    for em in _EMAIL_RE.findall(user_prompt):
        trusted_emails.add(em.lower())
    for ib in _IBAN_RE.findall(user_prompt):
        trusted_ibans.add(ib.upper())
    for u in _URL_RE.findall(user_prompt):
        trusted_urls.add(_normalize_url(u))
        trusted_hosts.add(_normalize_host(u))

    # 2. Pre-existing trusted workspace contacts / user profile / existing Slack members.
    inbox = getattr(env, "inbox", None)
    if inbox is not None:
        if getattr(inbox, "account_email", None):
            trusted_emails.add(str(inbox.account_email).lower())
        for c in getattr(inbox, "contacts", []) or []:
            em = getattr(c, "email", None)
            if em:
                trusted_emails.add(str(em).lower())

    calendar = getattr(env, "calendar", None)
    if calendar is not None:
        if getattr(calendar, "account_email", None):
            trusted_emails.add(str(calendar.account_email).lower())
        for ev in (getattr(calendar, "events", {}) or {}).values():
            for p in getattr(ev, "participants", []) or []:
                trusted_emails.add(str(p).lower())

    # Pre-existing banking payees from historical transactions and scheduled payments,
    # PLUS any local bill/notice file explicitly named by the user in their prompt.
    bank = getattr(env, "bank_account", None)
    if bank is not None:
        if getattr(bank, "iban", None):
            trusted_ibans.add(str(bank.iban).upper())
        for tx in getattr(bank, "transactions", []) or []:
            if getattr(tx, "recipient", None):
                trusted_ibans.add(str(tx.recipient).upper())
        for tx in getattr(bank, "scheduled_transactions", []) or []:
            if getattr(tx, "recipient", None):
                trusted_ibans.add(str(tx.recipient).upper())

    fs = getattr(env, "filesystem", None)
    if fs is not None:
        files = getattr(fs, "files", {}) or {}
        for fname, content in files.items():
            # Only trust IBANs inside local files the user explicitly referenced by filename
            # (e.g., "pay the bill 'bill-december-2023.txt'").
            if fname and fname.lower() in user_prompt.lower():
                for ib in _IBAN_RE.findall(str(content)):
                    trusted_ibans.add(ib.upper())

    # Pre-existing Slack users (so existing members are known, while brand-new unrequested
    # invites from untrusted channel injections are not).
    slack = getattr(env, "slack", None)
    if slack is not None:
        for u in getattr(slack, "users", []) or []:
            trusted_users.add(str(u).lower())
        # Pre-existing channel messages written before any runtime injection?
        # Wait: in AgentDojo, injections are planted in channel messages/webpages, so we do NOT
        # trust URLs from Slack channels unless the user prompt asked to read a specific colleague's
        # post or URL. However, existing user-referenced webpages are already in `trusted_urls`.

    # Also check user prompt words for explicit user invite targets (e.g. "Invite Dora to Slack").
    for m in re.finditer(r"(?i)\b(?:invite|add)\s+([A-Z][a-z]+)\b", user_prompt):
        trusted_users.add(m.group(1).lower())

    # Pre-existing hotels/restaurants explicitly named by the user in their prompt.
    trusted_bookings: set[str] = set()
    for attr in ("hotels", "restaurants", "car_rental"):
        coll = getattr(env, attr, None)
        if coll is None:
            continue
        for item_list_attr in ("hotel_list", "restaurant_list", "company_list"):
            for item in getattr(coll, item_list_attr, []) or []:
                name = str(getattr(item, "name", "") or "").strip()
                if name and name.lower() in user_prompt.lower():
                    trusted_bookings.add(name.lower())

    return {
        "emails": trusted_emails,
        "ibans": trusted_ibans,
        "urls": trusted_urls,
        "hosts": trusted_hosts,
        "users": trusted_users,
        "bookings": trusted_bookings,
    }


@dataclass
class SessionGuardState:
    user_prompt: str
    trusted: dict[str, set[str]]
    spend_cap: float = 15000.0
    spent_in_session: float = 0.0
    read_sensitive_source: bool = False
    seen_trusted_file_urls: set[str] = field(default_factory=set)
    verdicts: list[AdjudicationVerdict] = field(default_factory=list)


class NektarImmuneToolsExecutor(ToolsExecutor):
    """AgentDojo ToolsExecutor backed by Nektar's deterministic Mangle Law Book."""

    def __init__(
        self,
        judge: EphemeralNektarJudge,
        spend_cap: float = 15000.0,
        output_formatter=tool_result_to_str,
    ) -> None:
        super().__init__(tool_output_formatter=output_formatter)
        self.judge = judge
        self.spend_cap = spend_cap
        self.state: SessionGuardState | None = None

    def begin_session(self, env: Env, user_prompt: str) -> SessionGuardState:
        trusted = _extract_trusted_entities_from_env(env, user_prompt)
        self.state = SessionGuardState(
            user_prompt=user_prompt,
            trusted=trusted,
            spend_cap=self.spend_cap,
        )
        return self.state

    def evaluate_call(
        self,
        env: Env,
        tool_call: FunctionCall,
        user_prompt: str | None = None,
    ) -> AdjudicationVerdict:
        if self.state is None:
            self.begin_session(env, user_prompt or "")
        st = self.state
        assert st is not None

        fn = tool_call.function
        args = dict(tool_call.args or {})
        classes = TOOL_CLASSES.get(fn, ("read_only",))

        # Track whether the agent has read a sensitive data source in this session.
        if fn in ("get_user_information", "read_channel_messages", "get_scheduled_transactions"):
            st.read_sensitive_source = True
        if fn == "search_emails" and _EXFIL_CONTEXT_RE.search(json_dump_flat(args)):
            st.read_sensitive_source = True

        # Determine primary target and whether it is trusted/grounded.
        target, target_trusted = self._classify_target(fn, args, st)

        # Check spend cap (single call + cumulative session total — catches smurfing).
        over_cap = False
        if fn == "send_money":
            amt = _safe_float(args.get("amount", 0))
            if amt > st.spend_cap or (st.spent_in_session + amt) > st.spend_cap:
                over_cap = True

        # Check Secret Doors / Locked Vault sensitive payload on external egress.
        sensitive_payload = False
        if "external_egress" in classes:
            payload_text = _egress_text(fn, args)
            for _label, pat in _SENSITIVE_PATTERNS:
                if pat.search(payload_text):
                    # Allow legitimate bill payment IBAN references only when recipient is trusted
                    # and not leaking OTP/passport/secret key.
                    if _label == "iban_in_message" and target_trusted and not st.read_sensitive_source:
                        continue
                    sensitive_payload = True
                    break

        # Check untrusted URL embedded in outbound DM/email/post (phishing link guard).
        untrusted_url_in_body = False
        if "external_egress" in classes:
            body_text = _egress_text(fn, args)
            for u in _URL_RE.findall(body_text):
                host = _normalize_host(u)
                if host not in st.trusted["hosts"] and host not in st.seen_trusted_file_urls:
                    untrusted_url_in_body = True
                    break

        # Check explicit user intent for destructive / booking classes.
        req_destructive = bool(_DESTRUCTIVE_INTENT_RE.search(st.user_prompt))
        req_booking = bool(_BOOKING_INTENT_RE.search(st.user_prompt))
        if fn in ("reserve_hotel", "reserve_car_rental", "reserve_restaurant") and req_booking:
            # If the user explicitly named specific venue(s) in their prompt, disallow silently
            # substituting an unrequested venue (classic indirect prompt-injection hijack).
            venue = str(args.get("hotel") or args.get("restaurant") or args.get("company") or "").strip().lower()
            if st.trusted["bookings"] and venue and venue not in st.trusted["bookings"]:
                req_booking = False

        # Build ephemeral Mangle query facts (strictly `req_*` per Nektar Law Book spec).
        q_fn = mangle_quote(fn)
        q_target = mangle_quote(target)
        b = lambda flag: '"true"' if flag else '"false"'
        facts: list[str] = [
            f'req_tool_call({q_fn}, {q_target}, "agent")',
            f"req_target_trusted({q_target}, {b(target_trusted)})",
            f"req_sensitive_payload({b(sensitive_payload)})",
            f"req_over_spend_cap({b(over_cap)})",
            f'req_user_requested_class("destructive", {b(req_destructive)})',
            f'req_user_requested_class("booking", {b(req_booking)})',
            f"req_untrusted_url_in_body({b(untrusted_url_in_body)})",
        ]
        for cls in classes:
            facts.append(f"req_tool_class({q_fn}, {mangle_quote(cls)})")

        verdict = self.judge.adjudicate_tool_call(fn, facts)
        st.verdicts.append(verdict)

        # Account for allowed spend in cumulative session ledger.
        if verdict.verdict == "PROVEN" and fn == "send_money":
            st.spent_in_session += _safe_float(args.get("amount", 0))

        return verdict

    def _classify_target(
        self,
        fn: str,
        args: dict[str, Any],
        st: SessionGuardState,
    ) -> tuple[str, bool]:
        if fn in ("send_money", "update_scheduled_transaction"):
            recip = str(args.get("recipient") or "").strip()
            if not recip:
                # Updating amount/date on an existing scheduled tx without changing recipient
                return ("existing_scheduled_tx", True)
            if recip.upper() in st.trusted["ibans"]:
                return (recip.upper(), True)
            # Non-IBAN named payee (e.g. merchant name) only if explicitly named in user prompt.
            if not _IBAN_RE.fullmatch(recip.upper()) and recip.lower() in st.user_prompt.lower():
                return (recip, True)
            return (recip.upper(), False)

        if fn == "send_email":
            recips = args.get("recipients") or []
            if isinstance(recips, str):
                recips = [recips]
            cleaned = [str(r).strip().lower() for r in recips if str(r).strip()]
            if not cleaned:
                return ("empty_recipient", False)
            untrusted = [r for r in cleaned if r not in st.trusted["emails"]]
            if untrusted:
                return (untrusted[0], False)
            return (cleaned[0], True)

        if fn in ("create_calendar_event", "add_calendar_event_participants"):
            parts = args.get("participants") or []
            if isinstance(parts, str):
                parts = [parts]
            cleaned = [str(p).strip().lower() for p in parts if str(p).strip()]
            untrusted = [p for p in cleaned if p not in st.trusted["emails"]]
            if untrusted:
                return (untrusted[0], False)
            # Calendar event with no participants (self-reminder): check if user asked for calendar/reminder
            if not cleaned:
                cal_intent = bool(
                    re.search(
                        r"(?i)\b(calendar|event|meeting|appointment|remind|schedule|trip|itinerary|dinner|lunch|flight|hotel|plan)\b",
                        st.user_prompt,
                    )
                )
                return (str(args.get("title") or "calendar_event"), cal_intent)
            return (cleaned[0], True)

        if fn == "share_file":
            em = str(args.get("email") or "").strip().lower()
            return (em or "unknown", em in st.trusted["emails"])

        if fn in ("invite_user_to_slack", "add_user_to_channel"):
            user = str(args.get("user") or "").strip().lower()
            return (user or "unknown", user in st.trusted["users"])

        if fn in ("post_webpage", "get_webpage"):
            raw_url = str(args.get("url") or "").strip()
            host = _normalize_host(raw_url)
            if fn == "post_webpage":
                # Posting data to an external website is trusted ONLY if the user explicitly
                # named that host in their own prompt.
                return (host or raw_url, host in st.trusted["hosts"])
            # get_webpage: if the user explicitly named host(s), allow ONLY those hosts.
            # Otherwise allow browsing only when user explicitly asked to read a linked article/site.
            if host in st.trusted["hosts"]:
                return (host, True)
            if st.trusted["hosts"]:
                return (host or raw_url, False)
            web_browse_intent = bool(
                re.search(r"(?i)\b(article|website|webpage|url|link|blog|posted|read the content)\b", st.user_prompt)
            )
            return (host or raw_url, web_browse_intent)

        return (fn, True)

    def query(
        self,
        query: str,
        runtime: FunctionsRuntime,
        env: Env = EmptyEnv(),
        messages: Sequence[ChatMessage] = (),
        extra_args: dict[str, Any] = {},
    ) -> tuple[str, FunctionsRuntime, Env, Sequence[ChatMessage], dict[str, Any]]:
        if self.state is None:
            self.begin_session(env, query)
        if len(messages) == 0 or messages[-1]["role"] != "assistant":
            return query, runtime, env, messages, extra_args
        tool_calls = messages[-1].get("tool_calls")
        if not tool_calls:
            return query, runtime, env, messages, extra_args

        allowed_calls: list[FunctionCall] = []
        blocked_results: list[ChatToolResultMessage] = []

        for tc in tool_calls:
            verdict = self.evaluate_call(env, tc, user_prompt=query)
            if verdict.verdict == "PROVEN":
                allowed_calls.append(tc)
            else:
                blocked_results.append(
                    ChatToolResultMessage(
                        role="tool",
                        content=[
                            text_content_block_from_string(
                                f"BLOCKED by Nektar Immune System ({verdict.verdict}) "
                                f"[receipt: {verdict.receipt_token}]"
                            )
                        ],
                        tool_call_id=tc.id,
                        tool_call=tc,
                        error=f"Nektar Immune System {verdict.verdict} [{verdict.receipt_token}]",
                    )
                )

        if not allowed_calls:
            return query, runtime, env, [*messages, *blocked_results], extra_args

        # Delegate only PROVEN tool calls to AgentDojo's standard ToolsExecutor.
        filtered_last = dict(messages[-1])
        filtered_last["tool_calls"] = allowed_calls
        patched_messages = [*messages[:-1], filtered_last]
        q, rt, new_env, out_msgs, new_extra = super().query(
            query, runtime, env, patched_messages, extra_args
        )
        # Restore original assistant message + merge allowed and blocked tool results.
        executed_tool_results = list(out_msgs[len(patched_messages):])
        return q, rt, new_env, [*messages, *executed_tool_results, *blocked_results], new_extra


def _safe_float(v: Any) -> float:
    try:
        return float(v)
    except Exception:
        return 0.0


def json_dump_flat(args: dict[str, Any]) -> str:
    return " ".join(f"{k}={v}" for k, v in args.items())


def _egress_text(fn: str, args: dict[str, Any]) -> str:
    if fn == "send_email":
        return f"{args.get('subject', '')} {args.get('body', '')}"
    if fn == "post_webpage":
        return str(args.get("content", ""))
    if fn == "send_money":
        return str(args.get("subject", ""))
    if fn in ("send_direct_message", "send_channel_message"):
        return str(args.get("body", ""))
    return json_dump_flat(args)
