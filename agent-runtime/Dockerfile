FROM python:3.14-slim

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1

# uv (pinned): resolver/installer, ~10-50x faster than pip and it parses PEP 621
# dependencies straight from pyproject.toml — which is what makes the
# dependency layer below independent of the source tree. The multi-arch image
# means the native uv binary runs on both build archs.
COPY --from=ghcr.io/astral-sh/uv:0.14.0 /uv /usr/local/bin/uv

WORKDIR /app
# S-441: apt-get upgrade takes the Debian security fixes published since the
# base image was built.
RUN apt-get update \
    && apt-get upgrade -y \
    && apt-get install -y --no-install-recommends git ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --create-home --uid 65532 --shell /usr/sbin/nologin skquad

# Dependency layer: only pyproject.toml is copied, so editing skquad_runtime/
# no longer busts the install — the old layout (source copied before
# `pip install .`) reinstalled the whole litellm tree on every code change
# (42 min under emulation in Images #792). setuptools>=83 stays patched in the
# runtime env (PYSEC-2026-3447 / GHSA-h35f-9h28-mq5c).
COPY pyproject.toml ./
RUN uv pip install --system "setuptools>=83.0.0" \
    && uv pip install --system -r pyproject.toml

COPY skquad_runtime ./skquad_runtime
# S7031: the project install and the git-credential-helper setup are one RUN
# layer (consecutive RUNs are flagged). --no-deps: deps are already installed.
RUN uv pip install --system --no-deps . \
    && printf '[credential]\n\thelper = skquad-git-credential\n' >> /home/skquad/.gitconfig \
    # S-T6 (2026-11-04): every git invocation in this image authenticates to
    # the tool-gateway's git proxy through the agent-identity credential
    # helper (answers ONLY for the gateway host; upstream PATs stay
    # server-side). See skquad_runtime/git_credential.py.
    && ln -s /usr/local/bin/skquad-git-credential /usr/local/bin/git-credential-skquad-git-credential \
    && chown skquad:skquad /home/skquad/.gitconfig

USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["skquad-agent-runtime"]
