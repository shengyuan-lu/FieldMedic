FROM python:3.12-slim

# Unprivileged service account inside the container
RUN useradd --system --uid 10001 --create-home fieldmedic \
 && mkdir -p /var/log/fieldmedic && chown fieldmedic /var/log/fieldmedic

WORKDIR /app
COPY pyproject.toml README.md ./
COPY src ./src
RUN pip install --no-cache-dir .

USER fieldmedic
ENTRYPOINT ["fieldmedic"]
