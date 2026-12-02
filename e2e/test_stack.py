"""End-to-end test of the full stack started with the root docker-compose.yml.

It goes through both services, both databases and RabbitMQ:

  sign up in ms-users -> create a course in ms-courses -> ms-courses publishes
  a notification to RabbitMQ -> ms-users consumes it, looks up the user's
  device token in MongoDB and "sends" the push (recorded at /dev/outbox).

Run it with the stack up:

  docker compose up -d --build --wait
  pip install -r e2e/requirements.txt
  pytest e2e
"""

import os
import time
import uuid
from datetime import datetime, timedelta

import pytest
import requests

USERS = os.getenv("MS_USERS_URL", "http://localhost:8001")
COURSES = os.getenv("MS_COURSES_URL", "http://localhost:8000")


def sign_up(role: str) -> dict:
    uid = f"e2e-{role}-{uuid.uuid4().hex[:8]}"
    user = {
        "uid": uid,
        "token": f"dev-{uid}",  # dev mode accepts dev-<uid> as a valid token
        "notifToken": f"device-{uid}",
        "email": f"{uid}@example.com",
        "name": role.title(),
    }
    resp = requests.post(f"{USERS}/auth/signup", json=user, timeout=10)
    assert resp.status_code == 201, resp.text
    return {**user, "id": resp.json()["data"]["id"]}


def wait_for_push(device_token: str, title: str, timeout: float = 20) -> dict:
    """Poll ms-users' dev outbox until a push with this title reaches the device."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        sent = requests.get(f"{USERS}/dev/outbox", timeout=10).json()["data"] or []
        for notif in sent:
            if notif["title"] == title and device_token in (notif["tokens"] or []):
                return notif
        time.sleep(0.5)
    pytest.fail(f"no push {title!r} reached {device_token} within {timeout}s")


@pytest.fixture(scope="module")
def course():
    teacher = sign_up("teacher")
    student = sign_up("student")

    resp = requests.post(
        f"{COURSES}/courses/subjects/",
        json={"title": "Distributed Systems", "credits": 6, "minimum_credits": 0},
        timeout=10,
    )
    assert resp.status_code in (200, 201), resp.text
    subject_id = resp.json()["data"]["id"]

    today = datetime.now().replace(hour=0, minute=0, second=0, microsecond=0)
    resp = requests.post(
        f"{COURSES}/courses/",
        json={
            "title": "Distributed Systems 2026",
            "description": "End-to-end test course",
            "quota": 10,
            "subject_id": subject_id,
            "date_start": (today + timedelta(days=7)).isoformat(),
            "date_finish": (today + timedelta(days=120)).isoformat(),
            "user_id": teacher["id"],
        },
        timeout=10,
    )
    assert resp.status_code == 201, resp.text
    return {"id": resp.json()["data"]["id"], "teacher": teacher, "student": student}


def test_creating_a_course_notifies_the_teacher(course):
    teacher = course["teacher"]
    push = wait_for_push(teacher["notifToken"], "You made a new course!")
    assert push["metadata"]["course_id"] == str(course["id"])


def test_enrolling_checks_ms_users_and_notifies_the_student(course):
    student = course["student"]

    # ms-courses asks ms-users whether the student exists before enrolling.
    resp = requests.post(
        f"{COURSES}/courses/enrollment",
        json={"user_id": student["id"], "course_id": course["id"], "role": "student", "status": "In Progress"},
        timeout=10,
    )
    assert resp.status_code == 200, resp.text

    wait_for_push(student["notifToken"], "You have joined a new course!")

    # Unknown users are rejected, because ms-users doesn't know them.
    resp = requests.post(
        f"{COURSES}/courses/enrollment",
        json={"user_id": "000000000000000000000000", "course_id": course["id"], "role": "student", "status": "In Progress"},
        timeout=10,
    )
    assert resp.status_code >= 400


def test_ms_courses_authorizes_through_ms_users(course):
    module = {"course_id": course["id"], "module_name": "Consensus", "module_description": "Raft and Paxos"}

    # The student's token is valid, but only teachers can add modules.
    resp = requests.post(
        f"{COURSES}/courses/modules", json=module, headers={"Token": course["student"]["token"]}, timeout=10
    )
    assert resp.status_code == 403, resp.text

    resp = requests.post(
        f"{COURSES}/courses/modules", json=module, headers={"Token": "dev-nobody"}, timeout=10
    )
    assert resp.status_code == 401, resp.text

    resp = requests.post(
        f"{COURSES}/courses/modules", json=module, headers={"Token": course["teacher"]["token"]}, timeout=10
    )
    assert resp.status_code == 201, resp.text


def test_muted_users_get_no_push(course):
    student = course["student"]
    resp = requests.put(
        f"{USERS}/notifications/{student['id']}/mute", headers={"Token": student["token"]}, timeout=10
    )
    assert resp.status_code == 200, resp.text

    title = "Muted check"
    resp = requests.post(
        f"{USERS}/notifications",
        json={"Title": title, "Message": "should not arrive", "Users": [student["id"]]},
        headers={"X-Service-Key": os.getenv("SERVICE_API_KEY", "local-service-key")},
        timeout=10,
    )
    assert resp.status_code == 201, resp.text

    sent = requests.get(f"{USERS}/dev/outbox", timeout=10).json()["data"] or []
    assert not any(n["title"] == title and student["notifToken"] in (n["tokens"] or []) for n in sent)
