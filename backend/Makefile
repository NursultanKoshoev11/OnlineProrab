API_IMAGE ?= stroy-api:production
PRODUCTION_ENV_FILE ?= /opt/stroy-api/.env

run:
	go run ./cmd/api

# Runs every test, including the database-backed ones. Without
# TEST_DATABASE_URL those 38 tests now fail instead of skipping silently.
test:
	go test ./...

# Starts a throwaway Postgres, runs the full suite against it, and stops it.
TEST_PG_CONTAINER ?= onlineprorab-test-pg
TEST_PG_PORT ?= 55499
TEST_PG_PASSWORD ?= onlineprorab-test

test-db:
	@docker start $(TEST_PG_CONTAINER) >/dev/null 2>&1 || \
		docker run -d --name $(TEST_PG_CONTAINER) \
			-e POSTGRES_PASSWORD=$(TEST_PG_PASSWORD) \
			-p $(TEST_PG_PORT):5432 postgres:16-alpine >/dev/null
	@until docker exec $(TEST_PG_CONTAINER) pg_isready -U postgres >/dev/null 2>&1; do sleep 1; done
	TEST_DATABASE_URL="postgres://postgres:$(TEST_PG_PASSWORD)@127.0.0.1:$(TEST_PG_PORT)/postgres?sslmode=disable" go test ./...

test-db-stop:
	-docker stop $(TEST_PG_CONTAINER)
	-docker rm $(TEST_PG_CONTAINER)

prod-up:
	docker build --pull --file Dockerfile --tag $(API_IMAGE) .
	API_IMAGE=$(API_IMAGE) docker compose --env-file $(PRODUCTION_ENV_FILE) -f docker-compose.prod.yml up --detach --no-build --pull never --wait api

prod-logs:
	API_IMAGE=$(API_IMAGE) docker compose --env-file $(PRODUCTION_ENV_FILE) -f docker-compose.prod.yml logs -f api

prod-down:
	API_IMAGE=$(API_IMAGE) docker compose --env-file $(PRODUCTION_ENV_FILE) -f docker-compose.prod.yml down