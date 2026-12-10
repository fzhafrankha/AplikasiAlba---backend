#!/usr/bin/env python3
"""End-to-end smoke test against a running local API.

Requires the development setup: log mailer (SMTP_USERNAME empty, OTP codes read from the API log)
and S3 storage from docker-compose.

    ADMIN_PASSWORD=... bin/migrate create-admin admin+e2e@trevora.test "E2E Admin"
    python3 scripts/e2e_smoke.py --log api.log --admin-email admin+e2e@trevora.test --admin-password ...
"""
import argparse, base64, hashlib, hmac, json, re, struct, sys, time, uuid, urllib.request, urllib.error
from datetime import date, timedelta

ap = argparse.ArgumentParser()
ap.add_argument("--base", default="http://localhost:8080")
ap.add_argument("--log", required=True, help="API log file (dev mailer prints OTP codes there)")
ap.add_argument("--admin-email", required=True)
ap.add_argument("--admin-password", required=True)
args = ap.parse_args()

BASE, API = args.base, args.base + "/api/v1"
failures = []


def call(method, path, body=None, token=None, headers=None, expect=None, raw_url=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(raw_url or (API + path), data=data, method=method)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    for k, v in (headers or {}).items():
        req.add_header(k, v)
    try:
        with urllib.request.urlopen(req) as r:
            status, out = r.status, r.read()
    except urllib.error.HTTPError as e:
        status, out = e.code, e.read()
    try:
        js = json.loads(out) if out else None
    except ValueError:
        js = out.decode()
    if expect is not None and status != expect:
        failures.append(f"{method} {path}: expected {expect}, got {status}")
        print("FAIL", method, path, status, js)
    return status, js


def ok(label, cond, detail=""):
    print(("PASS " if cond else "FAIL ") + label + ("" if cond else f" -> {detail}"))
    if not cond:
        failures.append(label)


def err(js):
    return (js or {}).get("error", {}).get("code") if isinstance(js, dict) else None


def otp_for(email):
    for _ in range(30):
        lines = [l for l in open(args.log) if "DEV EMAIL" in l and email in l]
        if lines:
            return re.search(r"\\n\\n(\d{6})\\n\\n", lines[-1]).group(1)
        time.sleep(0.3)
    raise RuntimeError("no OTP email for " + email)


def totp(secret):
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    h = hmac.new(key, struct.pack(">Q", int(time.time()) // 30), hashlib.sha1).digest()
    o = h[-1] & 15
    return "%06d" % ((struct.unpack(">I", h[o:o + 4])[0] & 0x7FFFFFFF) % 1000000)


run = uuid.uuid4().hex[:6]

# ---- admin with mandatory TOTP
_, adm = call("POST", "/auth/login", {"identifier": args.admin_email, "password": args.admin_password}, expect=200)
ok("admin login requires MFA, no tokens yet", adm["data"]["mfa_required"] and not adm["data"].get("tokens"))
_, setup = call("POST", "/auth/mfa/setup", {"mfa_token": adm["data"]["mfa_token"]}, expect=200)
_, adm = call("POST", "/auth/mfa/verify", {"mfa_token": adm["data"]["mfa_token"], "code": totp(setup["data"]["secret"])}, expect=200)
ADMIN = adm["data"]["tokens"]["access_token"]

_, cs = call("GET", "/countries?search=japan", token=ADMIN, expect=200)
JP = cs["data"][0]["id"]
_, cs = call("GET", "/countries?search=indonesia", token=ADMIN, expect=200)
ID = cs["data"][0]["id"]

_, d = call("POST", "/admin/destinations", {"country_id": JP, "name": f"Tokyo {run}", "latitude": 35.68, "longitude": 139.76,
                                             "tags": ["culture", "food"], "popularity_score": 90}, token=ADMIN, expect=201)
DEST = d["data"]["id"]
_, p = call("POST", "/admin/tourist-places", {"destination_id": DEST, "name": "Senso-ji", "category": "temple",
                                               "latitude": 35.7148, "longitude": 139.7967}, token=ADMIN, expect=201)
PLACE = p["data"]["id"]
ok("new place: crowd unavailable, no fake values", p["data"]["crowd"]["source"] == "unavailable" and p["data"]["crowd"]["typical_busyness"] is None)
pat = [{"day_of_week": dw, "hour": h, "level": 20 + h * 3} for dw in range(7) for h in range(6, 18)]
_, p = call("PUT", f"/admin/tourist-places/{PLACE}/crowd-patterns", {"patterns": pat}, token=ADMIN, expect=200)
ok("admin crowd data labelled estimated", p["data"]["crowd"]["source"] == "estimated" and p["data"]["crowd"]["label"].startswith("Perkiraan"))

visa = {"destination_country_id": JP, "nationality_country_id": ID, "visa_required": True, "visa_type": "Tourist",
        "max_stay_days": 15, "required_documents": ["passport", "flight_ticket", "hotel_booking"]}
_, v = call("POST", "/admin/visa-requirements", visa, token=ADMIN)
ok("visa data without official source rejected", err(v) == "OFFICIAL_SOURCE_REQUIRED", v)
call("POST", "/admin/visa-requirements", {**visa, "official_source_url": "https://www.mofa.go.jp/j_info/visit/visa/"}, token=ADMIN)

# ---- traveller auth
temail = f"siti.{run}@example.com"
_, reg = call("POST", "/auth/register", {"role": "traveller", "name": "Siti Aminah", "email": temail, "password": "secret-pass-1",
                                          "country_of_origin_id": ID}, expect=201)
TREF = reg["data"]["tokens"]["refresh_token"]
_, r = call("POST", "/auth/login", {"identifier": temail, "password": "wrong-pass"})
ok("wrong password gives generic error", err(r) == "INVALID_CREDENTIALS")
_, rf = call("POST", "/auth/refresh", {"refresh_token": TREF}, expect=200)
_, reuse = call("POST", "/auth/refresh", {"refresh_token": TREF})
ok("rotated refresh token cannot be reused", err(reuse) == "INVALID_REFRESH_TOKEN")
_, after = call("POST", "/auth/refresh", {"refresh_token": rf["data"]["tokens"]["refresh_token"]})
ok("reuse revokes the whole session family", err(after) == "INVALID_REFRESH_TOKEN")
_, lg = call("POST", "/auth/login", {"identifier": temail, "password": "secret-pass-1"}, expect=200)
TRAV = lg["data"]["tokens"]["access_token"]

call("PATCH", "/me/traveller-profile", {"passport_number": "A1234567", "passport_expiration_date": "2030-01-01",
                                        "passport_country_id": ID, "travel_preferences": ["culture", "food"]}, token=TRAV, expect=200)
_, me = call("GET", "/me", token=TRAV, expect=200)
ok("passport number masked", me["data"]["profile"]["passport_number_masked"] == "*****567" and "A1234567" not in json.dumps(me))

# ---- guide onboarding + KYC
gemail = f"alex.{run}@example.com"
_, greg = call("POST", "/auth/register", {"role": "tour_guide", "name": "Alex Tanaka", "email": gemail, "password": "secret-pass-2"}, expect=201)
GUIDE = greg["data"]["tokens"]["access_token"]
call("POST", "/auth/email/verify", {"code": otp_for(gemail)}, token=GUIDE, expect=200)
call("PATCH", "/me/tourguide-profile", {"bio": "Tokyo local", "experience_years": 5, "languages": ["en", "ja", "id"], "currency": "IDR"}, token=GUIDE, expect=200)
_, ps = call("POST", "/uploads/presign", {"purpose": "guide_kyc", "content_type": "image/png", "size_bytes": 68}, token=GUIDE, expect=201)
png = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
put = urllib.request.Request(ps["data"]["upload_url"], data=png, method="PUT", headers={"Content-Type": "image/png"})
ok("presigned upload to object storage", urllib.request.urlopen(put).status == 200)
_, kyc_other = call("POST", "/me/tourguide-profile/verification", {"documents": [{"type": "id_card", "file_key": ps["data"]["file_key"].replace(greg["data"]["user"]["id"], str(uuid.uuid4()))}],
                    "bank_account": {"bank_name": "BCA", "account_number": "1", "account_holder": "X"}}, token=GUIDE)
ok("cannot attach a file key owned by someone else", err(kyc_other) == "INVALID_FILE_KEY", kyc_other)
date0 = (date.today() + timedelta(days=20)).isoformat()
_, sc = call("POST", "/tour-schedules", {"destination_id": DEST, "title": "Tokyo City Tour", "date": date0, "start_time": "09:00",
                                         "end_time": "17:00", "capacity": 3, "price": 1500000, "meeting_point": "Shibuya Station",
                                         "meeting_point_lat": 35.658, "meeting_point_lng": 139.7016}, token=GUIDE, expect=201)
SCHED = sc["data"]["id"]
ok("schedule localized to Asia/Tokyo (09:00 JST = 00:00Z)", sc["data"]["timezone"] == "Asia/Tokyo" and sc["data"]["starts_at"].endswith("T00:00:00Z"), sc["data"])
_, pub = call("POST", f"/tour-schedules/{SCHED}/publish", token=GUIDE)
ok("unverified guide cannot publish", err(pub) == "GUIDE_NOT_VERIFIED")
call("POST", "/me/tourguide-profile/verification", {"documents": [{"type": "id_card", "file_key": ps["data"]["file_key"]}],
     "bank_account": {"bank_name": "BCA", "account_number": "1234567890", "account_holder": "Alex Tanaka"}}, token=GUIDE, expect=200)
_, gp = call("GET", "/me", token=GUIDE)
GID = gp["data"]["profile"]["id"]
ok("guide sees masked bank account only", "1234567890" not in json.dumps(gp) and "7890" in gp["data"]["profile"]["bank_account_masked"])
_, av = call("PATCH", f"/admin/tourguides/{GID}/verify", {"verification_status": "verified"}, token=ADMIN, expect=200)
ok("admin sees decrypted bank + signed KYC url", av["data"]["bank_account"]["account_number"] == "1234567890"
   and av["data"]["verification_documents"][0]["url"].startswith("http"))
call("PATCH", f"/admin/tourguides/{GID}/commission", {"commission_rate": 12.5}, token=ADMIN, expect=200)
call("POST", f"/tour-schedules/{SCHED}/publish", token=GUIDE, expect=200)

# ---- trip, booking, payment
_, tr = call("POST", "/trips", {"country_id": JP, "destination_id": DEST, "start_date": date0, "duration_days": 3, "traveller_count": 2,
                                "budget_level": "medium", "preferences": ["culture"]}, token=TRAV, expect=201)
TRIP = tr["data"]["id"]
ok("traveller-created trip starts in planning", tr["data"]["status"] == "planning")
_, bk = call("POST", "/bookings", {"tour_schedule_id": SCHED, "participant_count": 2, "trip_id": TRIP}, token=TRAV)
ok("unverified email cannot book", err(bk) == "EMAIL_NOT_VERIFIED")
call("POST", "/auth/email/verify", {"code": otp_for(temail)}, token=TRAV, expect=200)
_, bk = call("POST", "/bookings", {"tour_schedule_id": SCHED, "participant_count": 2, "trip_id": TRIP}, token=TRAV, expect=201)
BOOK = bk["data"]["booking"]["id"]
ok("total price = 2 x 1.500.000", bk["data"]["booking"]["total_price"] == "3000000")
_, dup = call("POST", "/bookings", {"tour_schedule_id": SCHED, "participant_count": 1}, token=TRAV)
ok("second active booking on same schedule rejected", err(dup) == "DUPLICATE_BOOKING")
_, ob = call("POST", "/bookings", {"tour_schedule_id": SCHED, "participant_count": 4}, token=GUIDE)
ok("guide cannot create bookings", err(ob) == "FORBIDDEN")

# manual bank transfer: admin bank account -> instructions -> proof upload -> admin approve
_, acct = call("POST", "/admin/bank-accounts", {"bank_name": "BCA", "account_number": "1234 5678 90", "account_holder": "PT Trevora",
                                                "currency": "IDR"}, token=ADMIN, expect=201)
_, ins = call("GET", f"/bookings/{BOOK}/payment-instructions", token=TRAV, expect=200)
ok("instructions show amount + IDR account", ins["data"]["amount"] == "3000000" and any(a["id"] == acct["data"]["id"] for a in ins["data"]["bank_accounts"]))


def upload_proof(token):
    _, ps = call("POST", "/uploads/presign", {"purpose": "payment_proof", "content_type": "image/png", "size_bytes": len(png)}, token=token, expect=201)
    put = urllib.request.Request(ps["data"]["upload_url"], data=png, method="PUT", headers={"Content-Type": "image/png"})
    urllib.request.urlopen(put)
    return ps["data"]["file_key"]


proof = {"bank_account_id": acct["data"]["id"], "file_key": upload_proof(TRAV), "sender_name": "Siti Aminah", "sender_bank": "Mandiri",
         "transferred_amount": 3000000, "transfer_date": date.today().isoformat()}
idem = str(uuid.uuid4())
_, pay = call("POST", f"/bookings/{BOOK}/payment-proofs", proof, token=TRAV, headers={"Idempotency-Key": idem}, expect=201)
_, pay2 = call("POST", f"/bookings/{BOOK}/payment-proofs", proof, token=TRAV, headers={"Idempotency-Key": idem}, expect=201)
ok("proof submission is idempotent", pay["data"]["id"] == pay2["data"]["id"])
_, b = call("GET", f"/bookings/{BOOK}", token=TRAV)
ok("booking under review after proof", b["data"]["status"] == "awaiting_verification" and b["data"]["payment_status"] == "under_review", b["data"]["status"])
_, self_ok = call("POST", f"/admin/payments/{pay['data']['id']}/approve", token=TRAV)
ok("traveller cannot approve own payment", err(self_ok) == "FORBIDDEN")
_, queue = call("GET", "/admin/payments?status=submitted", token=ADMIN, expect=200)
ok("admin review queue shows proof with signed URL", any(p["id"] == pay["data"]["id"] and p["proof_url"].startswith("http") for p in queue["data"]))
_, rj = call("POST", f"/admin/payments/{pay['data']['id']}/reject", {"reason": "Bukti buram"}, token=ADMIN, expect=200)
_, b = call("GET", f"/bookings/{BOOK}", token=TRAV)
ok("rejected proof reopens booking for re-upload", b["data"]["status"] == "pending")
proof["file_key"] = upload_proof(TRAV)
_, pay = call("POST", f"/bookings/{BOOK}/payment-proofs", proof, token=TRAV, expect=201)
call("POST", f"/admin/payments/{pay['data']['id']}/approve", {"note": "Mutasi cocok"}, token=ADMIN, expect=200)
call("POST", f"/admin/payments/{pay['data']['id']}/approve", token=ADMIN, expect=200)  # double click
_, b = call("GET", f"/bookings/{BOOK}", token=TRAV)
ok("booking confirmed after verified payment", b["data"]["status"] == "confirmed" and b["data"]["payment_status"] == "paid")
_, t2 = call("GET", f"/trips/{TRIP}", token=TRAV)
ok("linked trip moved to upcoming", t2["data"]["status"] == "upcoming")
_, earn = call("GET", "/me/earnings", token=GUIDE, expect=200)
s0 = earn["data"]["summary"][0]
ok("guide earning pending, net of 12.5% commission", s0["currency"] == "IDR" and s0["pending"] == "2625000", s0)
ok("double approve did not double-book earnings", len(earn["data"]["earnings"]) == 1)
_, reg_t = call("GET", f"/tour-schedules/{SCHED}/registered-travellers", token=GUIDE, expect=200)
blob = json.dumps(reg_t)
ok("registered travellers: display name + count only", reg_t["data"]["total_people"] == 2 and temail not in blob and "Siti A." in blob, reg_t)
_, notif = call("GET", "/notifications", token=TRAV, expect=200)
kinds = {n["type"] for n in notif["data"]}
ok("payment + booking notifications stored", {"payment_success", "booking_confirmation"} <= kinds, kinds)

# ---- preparation
_, cl = call("GET", f"/trips/{TRIP}/documents/checklist", token=TRAV, expect=200)
ok("checklist from official visa data, visa required", cl["data"]["source"] == "official_visa_data" and "visa" in cl["data"]["required"], cl["data"])
_, pst = call("GET", f"/me/passport-status?destination_country_id={JP}&return_date={date0}", token=TRAV, expect=200)
ok("passport validity check", pst["data"]["status"] == "valid" and pst["data"]["validity_check"]["ok"] is True)
_, it = call("POST", f"/tourist-places/{PLACE}/add-to-trip", {"trip_id": TRIP, "day_number": 1, "scheduled_time": "10:00"}, token=TRAV, expect=201)
ok("place added to itinerary with directions link", it["data"]["directions_url"].startswith("https://www.google.com/maps/dir/"))

# ---- chat
_, room = call("POST", "/chat-rooms", {"kind": "guide", "booking_id": BOOK}, token=TRAV, expect=200)
call("POST", f"/chat-rooms/{room['data']['id']}/messages", {"type": "text", "content": "Halo, sampai jumpa di Shibuya!"}, token=TRAV, expect=201)
_, hist = call("GET", f"/chat-rooms/{room['data']['id']}/messages", token=GUIDE, expect=200)
ok("guide receives traveller chat", hist["data"][0]["content"] == "Halo, sampai jumpa di Shibuya!")
_, sup = call("POST", "/chat-rooms", {"kind": "support", "subject": "Payment problem"}, token=TRAV, expect=200)
call("POST", f"/chat-rooms/{sup['data']['id']}/messages", {"type": "text", "content": "Tolong bantu"}, token=TRAV, expect=201)
_, inbox = call("GET", "/admin/support-inbox?unanswered=true", token=ADMIN, expect=200)
ok("support inbox shows unanswered chat", any(r["id"] == sup["data"]["id"] for r in inbox["data"]))
_, tk = call("POST", "/ws/ticket", token=TRAV, expect=200)
ok("websocket ticket issued", len(tk["data"]["ticket"]) > 40)

# ---- cancellation with tiered refund (20 days ahead -> 100%), transferred manually by admin
_, cn = call("POST", f"/bookings/{BOOK}/cancel", {"reason": "Rencana berubah"}, token=TRAV)
ok("paid cancellation requires refund account", err(cn) == "REFUND_ACCOUNT_REQUIRED", cn)
call("POST", f"/bookings/{BOOK}/cancel", {"reason": "Rencana berubah", "refund_account": {"bank_name": "BRI", "account_number": "9876543210",
     "account_holder": "Siti Aminah"}}, token=TRAV, expect=200)
_, myref = call("GET", f"/bookings/{BOOK}/refunds", token=TRAV, expect=200)
ok("traveller sees pending refund with masked account", myref["data"][0]["status"] == "pending"
   and myref["data"][0]["destination_account"]["account_number"] == "******3210", myref["data"])
_, refs = call("GET", "/admin/refunds?status=pending", token=ADMIN, expect=200)
rf = [r for r in refs["data"] if r["booking_id"] == BOOK][0]
ok("admin sees full refund account and amount", rf["destination_account"]["account_number"] == "9876543210" and rf["amount"] == "3000000", rf)
call("POST", f"/admin/refunds/{rf['id']}/complete", {"reference": "TRF-REFUND-001"}, token=ADMIN, expect=200)
_, b = call("GET", f"/bookings/{BOOK}", token=TRAV)
ok("refund completed -> booking refunded", b["data"]["status"] == "refunded", b["data"]["status"])
_, sv = call("GET", f"/tour-schedules/{SCHED}", token=TRAV)
ok("seats released", sv["data"]["booked_count"] == 0, sv["data"]["booked_count"])
_, earn = call("GET", "/me/earnings", token=GUIDE)
ok("guide earning reversed after full refund", earn["data"]["earnings"][0]["status"] == "reversed", earn["data"]["earnings"][0])
_, ob = call("POST", "/bookings", {"tour_schedule_id": SCHED, "participant_count": 4}, token=TRAV)
ok("overbooking rejected", err(ob) == "BOOKING_SLOT_FULL")

# ---- RBAC / ownership
_, f1 = call("GET", "/admin/users", token=TRAV)
ok("traveller blocked from admin API", err(f1) == "FORBIDDEN")
_, f2 = call("GET", f"/trips/{TRIP}", token=GUIDE)
ok("guide cannot read trip without confirmed booking", err(f2) == "TRIP_NOT_FOUND")
_, f3 = call("GET", f"/bookings/{BOOK}", token=ADMIN)
ok("admin can read any booking", f3["success"])

_, rev = call("GET", "/admin/revenue", token=ADMIN, expect=200)
ok("revenue reported per currency", any(x["currency"] == "IDR" for x in rev["data"]["by_currency"]))
_, exp = call("GET", "/me/export", token=TRAV, expect=200)
ok("data export contains bookings and trips", len(exp["data"]["bookings"]) >= 1 and len(exp["data"]["trips"]) >= 1)

# ---- admin sub-roles
_, me = call("GET", "/me", token=ADMIN, expect=200)
ok("bootstrap admin is super_admin with all permissions", me["data"]["admin_roles"] == ["super_admin"] and "settings.write" in me["data"]["permissions"], me["data"])
femail = f"finance.{run}@trevora.test"
_, fa = call("POST", "/admin/users", {"role": "admin", "admin_roles": ["finance"], "name": "Finance", "email": femail,
                                      "password": "finance-pass-1"}, token=ADMIN, expect=201)
_, fl = call("POST", "/auth/login", {"identifier": femail, "password": "finance-pass-1"}, expect=200)
_, fs = call("POST", "/auth/mfa/setup", {"mfa_token": fl["data"]["mfa_token"]}, expect=200)
_, fl = call("POST", "/auth/mfa/verify", {"mfa_token": fl["data"]["mfa_token"], "code": totp(fs["data"]["secret"])}, expect=200)
FIN = fl["data"]["tokens"]["access_token"]
_, r = call("POST", "/admin/destinations", {"country_id": JP, "name": "Nope"}, token=FIN)
ok("finance admin blocked from catalog", err(r) == "FORBIDDEN", r)
call("GET", "/admin/revenue", token=FIN, expect=200)
_, r = call("PATCH", f"/admin/users/{fa['data']['id']}/admin-roles", {"admin_roles": ["super_admin"]}, token=FIN)
ok("finance admin cannot escalate itself", err(r) == "FORBIDDEN", r)

# ---- broadcast
aud = {"segment": "trip_country", "country_id": JP}
_, pv = call("POST", "/admin/broadcasts/preview", aud, token=ADMIN, expect=200)
ok("broadcast preview counts traveller with Japan trip", pv["data"]["recipient_count"] >= 1, pv)
_, bc = call("POST", "/admin/broadcasts", {"title": f"Info Jepang {run}", "body": "Periksa kembali dokumen perjalanan Anda.",
                                           "audience": aud}, token=ADMIN, expect=202)
_, r = call("POST", "/admin/broadcasts", {"title": "x", "body": "y", "audience": aud}, token=FIN)
ok("finance admin cannot broadcast", err(r) == "FORBIDDEN", r)
got = False
for _ in range(80):  # broadcast-dispatch runs every minute
    _, ns = call("GET", "/notifications", token=TRAV)
    if any(n["type"] == "announcement" and n["title"] == f"Info Jepang {run}" for n in (ns or {}).get("data") or []):
        got = True
        break
    time.sleep(1)
ok("broadcast delivered to traveller", got)

# ---- account deletion (UU PDP)
_, dl = call("POST", "/me/delete", {"password": "secret-pass-1"}, token=TRAV, expect=200)
_, gone = call("GET", "/me", token=TRAV)
ok("deleted account's tokens stop working", err(gone) == "TOKEN_REVOKED", gone)
_, relog = call("POST", "/auth/login", {"identifier": temail, "password": "secret-pass-1"})
ok("deleted account cannot log in", err(relog) == "INVALID_CREDENTIALS")

print("\n%d failure(s)" % len(failures))
sys.exit(1 if failures else 0)
