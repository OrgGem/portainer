package containers

import (
	"errors"
	"net/http"
	"strings"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/containerlogs"
	"github.com/portainer/portainer/api/http/middlewares"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/logs"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/libhttp/response"

	"github.com/rs/zerolog/log"
)

const (
	// logSearchBudget is how long one request reads before returning a partial result.
	logSearchBudget = 20 * time.Second
	// logWriteTimeout is how long a client has to take the response.
	logWriteTimeout = 2 * time.Minute
	defaultLogLimit = 100
	maxKeywordBytes = 256
)

// @id dockerContainerLogs
// @summary Search the log of a container
// @description Applies the time range, then the keyword, then the limit on the number of results.
// @description **Access policy**: authenticated
// @tags docker
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param environmentId path int true "Environment identifier"
// @param containerId path string true "Container identifier (full ID, short ID or name)"
// @param since query string false "Start of the time range in RFC 3339, inclusive"
// @param until query string false "End of the time range in RFC 3339, inclusive"
// @param keyword query string false "Text to find, without regard to case. A leading ! excludes it"
// @param limit query int false "Number of matching lines, 1 to 5000. Defaults to 100"
// @param context query int false "Lines to return around each match, 0 to 20"
// @param order query string false "Which matches to keep when there are more than limit" Enums(newest, oldest)
// @success 200 {object} containerlogs.Result "Success"
// @failure 400 "Invalid query or logging is disabled"
// @failure 403 "Permission denied to read the container logs"
// @failure 404 "Environment or container not found"
// @failure 429 "Too many searches are running"
// @failure 500 "Unable to read the log"
// @router /docker/{environmentId}/containers/{containerId}/logs [get]
func (handler *Handler) containerLogs(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")

	containerRef, err := request.RetrieveRouteVariableValue(r, "containerId")
	if err != nil {
		return httperror.BadRequest("Invalid container identifier route variable", err)
	}

	endpoint, err := middlewares.FetchEndpoint(r)
	if err != nil {
		return httperror.NotFound("Unable to find an environment on request context", err)
	}

	query, err := parseLogQuery(r)
	if err != nil {
		return httperror.BadRequest(err.Error(), err)
	}

	agentTargetHeader := r.Header.Get(portainer.PortainerAgentTargetHeader)

	container, accessErr := handler.inspectAuthorizedContainer(r, endpoint, containerRef, agentTargetHeader, "containers.logs", "Permission denied to read the container logs")
	if accessErr != nil {
		return accessErr
	}

	if container.ContainerJSONBase == nil || container.Config == nil || container.HostConfig == nil {
		return httperror.NotFound("Unable to find the container configuration", errors.New("incomplete container inspect"))
	}

	if container.HostConfig.LogConfig.Type == "none" {
		return httperror.BadRequest("Logging is disabled for this container", errors.New("log driver is none"))
	}

	scanned, done := func() {}, func() {}
	if query.Scans() {
		token, err := security.RetrieveTokenData(r)
		if err != nil {
			return httperror.InternalServerError("Unable to retrieve user authentication token", err)
		}
		var ok bool
		scanned, done, ok = handler.logSearches.start(token.ID, token.Role != portainer.AdministratorRole)
		if !ok {
			return httperror.NewError(http.StatusTooManyRequests, "Other log searches are running. Try again shortly.", errors.New("too many log searches"))
		}
	}
	defer done()

	cli, err := handler.dockerClientFactory.CreateClient(endpoint, agentTargetHeader, nil)
	if err != nil {
		return httperror.InternalServerError("Unable to connect to the Docker daemon", err)
	}
	defer logs.CloseAndLogErr(cli)

	result, err := containerlogs.Search(r.Context(), cli, container.ID, container.Config.Tty, query, logSearchBudget)
	if errors.Is(err, containerlogs.ErrNothingScanned) {
		return httperror.BadRequest(err.Error(), err)
	} else if err != nil {
		return httperror.InternalServerError("Unable to read the container logs", err)
	}

	// Tells the user whether older lines were never there or are already gone.
	if query.Keyword != "" || !query.Since.IsZero() || !query.Until.IsZero() {
		result.Oldest, err = containerlogs.Oldest(r.Context(), cli, container.ID, container.Config.Tty)
		if err != nil {
			log.Debug().Err(err).Str("container_id", container.ID).Msg("unable to read the oldest log line")
		}
	}

	scanned()
	// Without a deadline a client that stops reading keeps the result in memory.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(logWriteTimeout)); err != nil {
		log.Debug().Err(err).Msg("unable to limit the time to write the log")
	}
	return response.JSON(w, result)
}

func parseLogQuery(r *http.Request) (containerlogs.Query, error) {
	values := r.URL.Query()
	query := containerlogs.Query{Keyword: values.Get("keyword"), Limit: defaultLogLimit}

	var err error
	for name, target := range map[string]*time.Time{"since": &query.Since, "until": &query.Until} {
		if value := values.Get(name); value != "" {
			if *target, err = time.Parse(time.RFC3339Nano, value); err != nil || target.Unix() < 0 {
				return query, errors.New(name + " must be an RFC 3339 date and time")
			}
		}
	}

	if !query.Since.IsZero() && !query.Until.IsZero() && !query.Until.After(query.Since) {
		return query, errors.New("until must be later than since")
	}

	if len(query.Keyword) > maxKeywordBytes || strings.ContainsAny(query.Keyword, "\r\n\x00") {
		return query, errors.New("keyword must be a single line of at most 256 bytes")
	}

	if values.Has("limit") {
		query.Limit, err = request.RetrieveNumericQueryParameter(r, "limit", false)
		if err != nil || query.Limit < 1 || query.Limit > containerlogs.MaxLimit {
			return query, errors.New("limit must be between 1 and 5000")
		}
	}

	if values.Has("context") {
		query.Context, err = request.RetrieveNumericQueryParameter(r, "context", false)
		if err != nil || query.Context < 0 || query.Context > containerlogs.MaxContext {
			return query, errors.New("context must be between 0 and 20")
		}
	}

	switch values.Get("order") {
	case "", "newest":
	case "oldest":
		query.OldestFirst = true
	default:
		return query, errors.New("order must be newest or oldest")
	}

	return query, nil
}
