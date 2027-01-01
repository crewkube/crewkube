# A custom CrewKube runner built on Pydantic AI (an example, not a CrewKube component).
FROM python:3.13-slim@sha256:8ecf205d1da0963036b80808e1d91b2a92c6eb305ecf9e663b5b4934e33d0f1f
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
WORKDIR /runner
COPY requirements.txt .
# pip and setuptools are not needed at run time, and pip carries its own copies of urllib3 and msgpack.
RUN pip install --no-cache-dir --root-user-action=ignore -r requirements.txt \
    && pip uninstall --yes --root-user-action=ignore pip setuptools
COPY runner.py .
# Agent Pods run as non-root with a read-only root filesystem: a numeric user, and nothing written at run time.
USER 65532:65532
ENTRYPOINT ["python", "runner.py"]
