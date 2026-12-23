package chalk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/chalk-ai/chalk-go/auth"
	"github.com/chalk-ai/chalk-go/config"
	aggregatev1 "github.com/chalk-ai/chalk-go/gen/chalk/aggregate/v1"
	"github.com/chalk-ai/chalk-go/gen/chalk/aggregate/v1/aggregatev1connect"
	"github.com/chalk-ai/chalk-go/gen/chalk/container/v1/containerv1connect"
	"github.com/chalk-ai/chalk-go/gen/chalk/directvm/v1/directvmv1connect"
	"github.com/chalk-ai/chalk-go/gen/chalk/sandbox/v1/sandboxv1connect"
	serverv1 "github.com/chalk-ai/chalk-go/gen/chalk/server/v1"
	"github.com/chalk-ai/chalk-go/gen/chalk/server/v1/serverv1connect"
	"github.com/chalk-ai/chalk-go/internal"
	"github.com/chalk-ai/chalk-go/internal/ptr"
	"github.com/cockroachdb/errors"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type clientImpl struct {
	Client
	config    *config.Manager
	allocator memory.Allocator

	Branch        string
	QueryServer   string
	DeploymentTag string
	resourceGroup *string

	timeout    *time.Duration
	httpClient HTTPClient

	logger       LeveledLogger
	tokenManager *auth.Manager

	datasetMetadataClient serverv1connect.DatasetMetadataServiceClient
	customImageClient     sandboxv1connect.CustomImageServiceClient
	containerClient       containerv1connect.ContainerServiceClient
	aggregateClient       aggregatev1connect.AggregateServiceClient
	virtualMachineClient  directvmv1connect.DirectVmServiceClient
}

type HTTPClient interface {
	Do(req *http.Request) (*http.Response, error)
	Get(url string) (resp *http.Response, err error)
}

func (c *clientImpl) OfflineQuery(ctx context.Context, params OfflineQueryParamsComplete) (Dataset, error) {
	request := params.underlying

	if err := normalizeOfflineQueryParallelism(&request); err != nil {
		return Dataset{}, errors.Wrap(err, "validating offline query parallelism")
	}

	resolved, err := request.resolve()
	if err != nil {
		return Dataset{}, errors.Wrap(err, "resolving params")
	}

	var queryInput any
	if shouldUploadOfflineQueryInputAsTable(&request, resolved) {
		queryInput, err = c.uploadOfflineQueryInputAsTable(ctx, &request, resolved)
		if err != nil {
			return Dataset{}, errors.Wrap(err, "uploading offline query input")
		}
	}

	body, err := serializeOfflineQueryParamsWithInput(&request, resolved, queryInput)
	if err != nil {
		return Dataset{}, errors.Wrap(err, "serializing offline query params")
	}

	response := Dataset{}
	if err = c.sendRequest(
		ctx,
		&sendRequestParams{
			Method:    "POST",
			URL:       "v4/offline_query",
			Body:      body,
			Response:  &response,
			Versioned: resolved.versioned,
			Branch:    &request.Branch,
		},
	); err != nil {
		return Dataset{}, errors.Wrap(err, "sending request")
	}

	if len(response.Errors) > 0 {
		return Dataset{}, response.Errors
	}

	// Set the client reference for Wait() method
	response.client = c

	for idx := range response.Revisions {
		response.Revisions[idx].client = c
		// Set environment ID for each revision if not already set
		if response.Revisions[idx].EnvironmentID == "" {
			response.Revisions[idx].EnvironmentID = response.EnvironmentID
		}
	}

	return response, nil
}

func (c *clientImpl) OnlineQueryBulk(ctx context.Context, params OnlineQueryParamsComplete) (OnlineQueryBulkResult, error) {
	request := params.underlying

	resolved, err := request.resolveBulk()
	if err != nil {
		return OnlineQueryBulkResult{}, errors.Newf("resolving bulk query params")
	}

	for _, input := range resolved.inputs {
		kind := reflect.ValueOf(input).Kind()
		if !(kind == reflect.Slice || kind == reflect.Array) {
			return OnlineQueryBulkResult{}, errors.Newf(
				"inputs to bulk online query must be a slice or array, found: %s", kind.String(),
			)
		}
	}
	data, err := params.ToBytes(
		&SerializationOptions{
			ClientConfigBranchId: c.Branch,
			Allocator:            c.allocator,
			resolved:             resolved,
		},
	)
	if err != nil {
		return OnlineQueryBulkResult{}, errors.Wrap(err, "serializing online query params")
	}

	var resourceGroupOverride *string
	if params.underlying.ResourceGroup != "" {
		resourceGroupOverride = &params.underlying.ResourceGroup
	}

	response := OnlineQueryBulkResponse{allocator: c.allocator}
	var headers *http.Header
	err = c.sendRequest(
		ctx,
		&sendRequestParams{
			Method:                "POST",
			URL:                   "v1/query/feather",
			Body:                  data,
			Response:              &response,
			ResourceGroupOverride: resourceGroupOverride,
			Versioned:             resolved.versioned,
			Branch:                params.underlying.BranchId,
			IsEngineRequest:       true,
			ResponseHeaders:       headers,
		},
	)

	if err != nil {
		return OnlineQueryBulkResult{}, errors.Wrap(err, "sending request")
	}

	singleBulkResult, ok := response.QueryResults["0"]
	if !ok {
		return OnlineQueryBulkResult{}, errors.New("unexpected bulk online query response from server")
	}

	if len(singleBulkResult.Errors) > 0 {
		return OnlineQueryBulkResult{}, singleBulkResult.Errors
	}

	scalarsTable := singleBulkResult.ScalarData
	groupsTables := singleBulkResult.GroupsData

	if request.TranslateFqns {
		if scalarsTable != nil {
			scalarsTable = renameArrowTableColumns(scalarsTable, internal.TranslateWindowedFqn)
		}
		if groupsTables != nil {
			translated := make(map[string]arrow.Table, len(groupsTables))
			for k, t := range groupsTables {
				translated[internal.TranslateWindowedFqn(k)] = renameArrowTableColumns(t, internal.TranslateWindowedFqn)
			}
			groupsTables = translated
		}
	}

	return OnlineQueryBulkResult{
		ScalarsTable:    scalarsTable,
		GroupsTables:    groupsTables,
		Meta:            singleBulkResult.Meta,
		allocator:       c.allocator,
		ResponseHeaders: headers,
	}, nil
}

func (c *clientImpl) UploadFeatures(ctx context.Context, params UploadFeaturesParams) (UploadFeaturesResult, error) {
	convertedInputs, err := getConvertedInputsMap(params.Inputs)
	if err != nil {
		return UploadFeaturesResult{}, errors.Wrap(err, "converting input map keys")
	}
	recordBytes, err := internal.InputsToArrowBytes(convertedInputs, c.allocator)
	if err != nil {
		return UploadFeaturesResult{}, errors.Wrap(err, "converting inputs to Arrow Record bytes")
	}
	attrs := map[string]any{
		"features":          slices.Collect(maps.Keys(convertedInputs)),
		"table_compression": "uncompressed",
		"table_bytes":       recordBytes,
	}

	body, err := internal.ChalkMarshal(attrs)
	if err != nil {
		return UploadFeaturesResult{}, errors.Wrap(err, "marshaling upload features request")
	}

	response := UploadFeaturesResult{}
	err = c.sendRequest(
		ctx,
		&sendRequestParams{
			Method:          "POST",
			URL:             "v1/upload_features/multi",
			Body:            body,
			Response:        &response,
			IsEngineRequest: true,
		},
	)
	return response, errors.Wrap(err, "sending request")
}

func (c *clientImpl) OnlineQuery(ctx context.Context, params OnlineQueryParamsComplete, resultHolder any) (OnlineQueryResult, error) {
	request := params.underlying

	resolved, err := request.resolveSingle()
	if err != nil {
		return OnlineQueryResult{}, errors.Wrap(err, "resolving single query params")
	}

	serializedRequest, err := serializeOnlineQueryParams(&request, resolved)
	if err != nil {
		return OnlineQueryResult{}, errors.Wrap(err, "serializing online query params")
	}

	var resourceGroupOverride *string
	if params.underlying.ResourceGroup != "" {
		resourceGroupOverride = &params.underlying.ResourceGroup
	}

	var response onlineQueryResponseSerialized
	var headers *http.Header
	if err = c.sendRequest(
		ctx,
		&sendRequestParams{
			Method:                "POST",
			URL:                   "v1/query/online",
			Body:                  *serializedRequest,
			Response:              &response,
			Versioned:             resolved.versioned,
			Branch:                params.underlying.BranchId,
			ResourceGroupOverride: resourceGroupOverride,
			IsEngineRequest:       true,
			ResponseHeaders:       headers,
		},
	); err != nil {
		return OnlineQueryResult{}, errors.Wrap(err, "sending request")
	}
	if len(response.Errors) > 0 {
		serverErrors, err := deserializeChalkErrors(response.Errors)
		if err != nil {
			return OnlineQueryResult{}, errors.Wrap(err, "deserializing Chalk errors")
		}

		return OnlineQueryResult{}, serverErrors
	}

	features := make(map[string]FeatureResult)

	deserializedData, err := deserializeFeatureResults(response.Data)
	if err != nil {
		return OnlineQueryResult{}, errors.Wrap(err, "deserializing feature results")
	}

	if request.TranslateFqns {
		for i := range deserializedData {
			deserializedData[i].Field = internal.TranslateWindowedFqn(deserializedData[i].Field)
		}
	}

	for _, result := range deserializedData {
		features[result.Field] = result
	}

	result := OnlineQueryResult{
		Data:            deserializedData,
		Meta:            response.Meta,
		features:        features,
		allocator:       c.allocator,
		ResponseHeaders: headers,
	}

	if resultHolder != nil {
		if err := result.UnmarshalInto(resultHolder); err != nil {
			return result, errors.Wrap(err, "unmarshaling result")
		}
	}

	return result, nil
}

func (c *clientImpl) TriggerResolverRun(ctx context.Context, request TriggerResolverRunParams) (TriggerResolverRunResult, error) {
	response := TriggerResolverRunResult{}
	err := c.sendRequest(
		ctx,
		&sendRequestParams{
			Method:   "POST",
			URL:      "v1/runs/trigger",
			Body:     request,
			Response: &response,
		},
	)
	return response, errors.Wrap(err, "triggering resolver run")
}

func (c *clientImpl) TriggerAggregateBackfill(
	ctx context.Context,
	params TriggerAggregateBackfillParams,
) (*TriggerAggregateBackfillResult, error) {
	if params.StoreOffline != nil && *params.StoreOffline && (params.LowerBound == nil || params.UpperBound == nil) {
		return nil, errors.New("lower and upper bounds are required when StoreOffline is true")
	}

	var lowerBound, upperBound *timestamppb.Timestamp
	if params.LowerBound != nil {
		lowerBound = timestamppb.New(*params.LowerBound)
	}
	if params.UpperBound != nil {
		upperBound = timestamppb.New(*params.UpperBound)
	}

	planResponse, err := c.aggregateClient.PlanAggregateBackfill(ctx, connect.NewRequest(&aggregatev1.PlanAggregateBackfillRequest{
		Params: &aggregatev1.AggregateBackfillUserParams{
			Features:   params.Features,
			LowerBound: lowerBound,
			UpperBound: upperBound,
			Resolver:   params.Resolver,
			Exact:      params.Exact,
			Tags:       params.QueryTags,
			InputSql:   params.InputSQL,
		},
	}))
	if err != nil {
		return nil, errors.Wrap(err, "planning aggregate backfill")
	}
	if len(planResponse.Msg.Errors) > 0 {
		return nil, errors.Newf("planning aggregate backfill: %s", strings.Join(planResponse.Msg.Errors, "; "))
	}

	result := &TriggerAggregateBackfillResult{Plan: planResponse.Msg}
	if params.PlanOnly {
		return result, nil
	}

	for _, planned := range planResponse.Msg.Backfills {
		backfill := planned.GetBackfill()
		if backfill == nil {
			continue
		}

		request := &aggregatev1.CreateAggregateBackfillJobRequest{
			Resolver:            &backfill.Resolver,
			BucketFeature:       &backfill.DatetimeFeature,
			LowerBound:          backfill.LowerBound,
			UpperBound:          backfill.UpperBound,
			EnableProfiling:     params.EnableProfiling,
			AggregateBackfillId: &planResponse.Msg.AggregateBackfillId,
			QueryTags:           params.QueryTags,
			StoreOffline:        params.StoreOffline,
			InputSql:            backfill.InputSql,
		}
		request.AllowEmptyTiles = params.AllowEmptyTiles
		if params.ResourceGroup != nil {
			request.ResourceGroup = params.ResourceGroup
		}
		for _, series := range backfill.Series {
			for _, rule := range series.Rules {
				request.Features = append(request.Features, rule.DependentFeatures...)
			}
		}

		createResponse, err := c.aggregateClient.CreateAggregateBackfillJob(ctx, connect.NewRequest(request))
		if err != nil {
			return result, errors.Wrap(err, "creating aggregate backfill job")
		}
		if len(createResponse.Msg.Errors) > 0 {
			return result, errors.New("creating aggregate backfill job failed")
		}
		result.Jobs = append(result.Jobs, createResponse.Msg)
	}

	return result, nil
}

func (c *clientImpl) GetRunStatus(ctx context.Context, request GetRunStatusParams) (GetRunStatusResult, error) {
	response := GetRunStatusResult{}
	err := c.sendRequest(
		ctx,
		&sendRequestParams{
			Method:   "GET",
			URL:      fmt.Sprintf("v1/runs/%s", request.RunId),
			Body:     request,
			Response: &response,
		},
	)
	return response, errors.Wrap(err, "getting run status")
}

func (c *clientImpl) getDatasetUrls(ctx context.Context, RevisionId string) ([]string, error) {
	response := GetOfflineQueryJobResponse{}
	for !response.IsFinished {
		err := c.sendRequest(
			ctx,
			&sendRequestParams{
				Method:   "GET",
				URL:      fmt.Sprintf("v2/offline_query/%s", RevisionId),
				Response: &response,
			},
		)
		if err != nil {
			return []string{}, errors.Wrap(err, "getting dataset urls")
		}
		time.Sleep(500 * time.Millisecond)
	}

	return response.Urls, nil
}

func (c *clientImpl) saveUrlToDirectory(URL string, directory string) (err error) {
	resp, err := c.httpClient.Get(URL)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := resp.Body.Close()
		if err == nil {
			err = closeErr
		}
	}()

	parsedUrl, urlParseErr := url.Parse(URL)
	if urlParseErr != nil {
		return urlParseErr
	}
	destinationFilepath := filepath.Join(parsedUrl.Path[4:])

	directory, expandErr := internal.ExpandTilde(directory)
	if expandErr != nil {
		return fmt.Errorf("error getting home directory for path '%s' - please try an absolute path", directory)
	}
	destinationDirectory := filepath.Join(directory, filepath.Dir(destinationFilepath))

	if err = os.MkdirAll(destinationDirectory, os.ModePerm); err != nil {
		return err
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	destinationPath := filepath.Join(directory, destinationFilepath)
	return errors.Wrapf(os.WriteFile(destinationPath, data, os.ModePerm), "saving file to %s", destinationPath)
}

func (c *clientImpl) GetToken(ctx context.Context) (*TokenResult, error) {
	authSnapshot, err := c.tokenManager.GetAuth(ctx, time.Now().Add(authRefreshHeadroom))
	if err != nil {
		return nil, errors.WithStack(err)
	}
	res := authSnapshot.Token
	return &TokenResult{
		AccessToken:        res.AccessToken,
		PrimaryEnvironment: authSnapshot.EnvironmentID,
		ValidUntil:         res.ExpiresAt.AsTime(),
		Engines:            res.Engines,
	}, nil
}

func getBodyBuffer(body any) (io.Reader, error) {
	if body == nil {
		return nil, nil
	}
	switch v := body.(type) {
	case []byte:
		return bytes.NewBuffer(v), nil
	default:
		jsonBytes, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		return bytes.NewBuffer(jsonBytes), nil

	}
}

func (c *clientImpl) sendRequest(ctx context.Context, args *sendRequestParams) error {
	body, getBufferErr := getBodyBuffer(args.Body)
	if getBufferErr != nil {
		return getBufferErr
	}
	if args.Branch == nil && c.Branch != "" {
		args.Branch = &c.Branch
	}

	ctx, cancel := internal.GetContextWithTimeout(ctx, c.timeout)
	defer cancel()
	request, newRequestErr := http.NewRequestWithContext(ctx, args.Method, args.URL, body)
	if newRequestErr != nil {
		c.logger.Debugf("creating request: %s", newRequestErr.Error())
		return errors.Wrap(newRequestErr, "creating request")
	}

	headers := c.getHeaders(args.Branch, args.ResourceGroupOverride)
	request.Header = headers

	authSnapshot, err := c.tokenManager.GetAuth(ctx, time.Now().Add(authRefreshHeadroom))
	if err != nil {
		return errors.Wrap(err, "getting JWT for request")
	}

	setAuthHeaders(request.Header, authSnapshot)
	if args.Versioned {
		request.Header.Set("X-Chalk-Features-Versioned", "true")
	}

	if !strings.HasPrefix(request.URL.String(), "http:") && !strings.HasPrefix(request.URL.String(), "https:") {
		urlBase := c.config.GetAPIServer().Value
		if args.IsEngineRequest && args.Branch == nil {
			urlBase = c.config.GetJSONQueryServer().Value
		}
		var err error
		request.URL, err = url.Parse(fmt.Sprintf(
			"%s/%s",
			urlBase,
			request.URL.String(),
		))
		if err != nil {
			return errors.Wrap(err, "creating url")
		}
	}

	(c.logger).Debugf("Sending request to ", request.URL)
	res, err := c.httpClient.Do(request)
	if err != nil {
		return err
	}

	(c.logger).Debugf("Response Status: ", res.Status)
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		if closeErr := res.Body.Close(); closeErr != nil {
			return errors.Wrap(closeErr, "closing rejected response body")
		}
		res, err = c.retryRequest(ctx, *request, args.Body, res, authSnapshot)
		if err != nil {
			return err
		}
	}
	defer res.Body.Close()

	if res.StatusCode != 200 {
		clientError, err := getHttpError(c.logger, *res, *request)
		if err != nil {
			return errors.Wrap(err, "deserializing http error")
		}
		return clientError
	}

	args.ResponseHeaders = &res.Header
	out, _ := io.ReadAll(res.Body)
	castResponse, isBulkResponse := args.Response.(*OnlineQueryBulkResponse)
	if isBulkResponse {
		return castResponse.Unmarshal(out)
	}
	return json.Unmarshal(out, args.Response)
}

func (c *clientImpl) retryRequest(
	ctx context.Context,
	originalRequest http.Request,
	originalBody any,
	originalResponse *http.Response,
	rejectedAuth *auth.AuthSnapshot,
) (*http.Response, error) {
	originalBodyBuffer, getBufferErr := getBodyBuffer(originalBody)
	if getBufferErr != nil {
		return nil, getBufferErr
	}

	// New request needs to be constructed otherwise we were getting the error:
	//     HTTP/1.x transport connection broken
	ctx, cancel := internal.GetContextWithTimeout(ctx, c.timeout)
	defer cancel()
	newRequest, err := http.NewRequestWithContext(
		ctx,
		originalRequest.Method,
		originalRequest.URL.String(),
		originalBodyBuffer,
	)
	if err != nil {
		return nil, err
	}
	newRequest.Header = originalRequest.Header.Clone()
	authSnapshot, err := c.tokenManager.RefreshAuthAfterRejection(
		ctx,
		rejectedAuth,
		time.Now().Add(authRefreshHeadroom),
	)
	if err != nil {
		return originalResponse, errors.Wrap(err, "refreshing authentication after rejection")
	}

	setAuthHeaders(newRequest.Header, authSnapshot)
	res, err := c.httpClient.Do(newRequest)
	if err != nil {
		return nil, err
	}
	(c.logger).Debugf("Response Status for retried request: ", res.Status)

	return res, nil
}

func (c *clientImpl) getHeaders(
	branchOverride *string,
	resourceGroupOverride *string,
) http.Header {
	headers := http.Header{}

	headers.Set("Accept", "application/json")
	headers.Set("Content-Type", "application/json")
	headers.Set("User-Agent", internal.UserAgent())
	headers.Set("X-Chalk-Client-Id", string(c.config.ClientId.Value))

	var branchResolved string
	if branchOverride != nil && *branchOverride != "" {
		branchResolved = *branchOverride
	} else if c.Branch != "" {
		branchResolved = c.Branch
	}

	if branchResolved == "" {
		headers.Set("X-Chalk-Deployment-Type", "engine")
	} else {
		headers.Set("X-Chalk-Deployment-Type", "branch")
		headers.Set("X-Chalk-Branch-Id", branchResolved)
	}
	if c.DeploymentTag != "" {
		headers.Set("X-Chalk-Deployment-Tag", c.DeploymentTag)
	}

	headers.Set("X-Chalk-Env-Id", c.config.EnvironmentId.Value)
	if resourceGroupOverride != nil {
		headers.Set(HeaderKeyResourceGroup, *resourceGroupOverride)
	} else if c.resourceGroup != nil {
		headers.Set(HeaderKeyResourceGroup, *c.resourceGroup)
	}

	return headers
}

func getHttpError(logger LeveledLogger, res http.Response, req http.Request) (*HTTPError, error) {
	var errorResponse chalkHttpException
	out, _ := io.ReadAll(res.Body)
	err := json.Unmarshal(out, &errorResponse)
	logger.Errorf("API error response", err, errorResponse, string(out))

	clientError := HTTPError{
		Message:       "Unknown Chalk Server Error",
		Path:          req.URL.String(),
		StatusCode:    res.StatusCode,
		ContentLength: res.ContentLength,
		Trace:         errorResponse.Trace,
	}

	if errorResponse.Detail != nil {
		errDetailJson, err := json.Marshal(errorResponse.Detail)
		if err != nil {
			return nil, errors.Wrapf(
				err,
				"error marshalling error detail into string - original error detail: %v",
				errorResponse.Detail,
			)
		}
		clientError.Message = string(errDetailJson)
	}

	return &clientError, nil
}

func (c *clientImpl) GetOfflineQueryStatus(
	ctx context.Context,
	request GetOfflineQueryStatusParams,
) (GetOfflineQueryStatusResult, error) {
	response := GetOfflineQueryStatusResult{}
	url := fmt.Sprintf("v4/offline_query/%s/status", request.JobId)
	if request.ComputerId > 0 {
		url = fmt.Sprintf("v4/offline_query/%s/status/%d", request.JobId, request.ComputerId)
	}
	err := c.sendRequest(
		ctx,
		&sendRequestParams{
			Method:   "GET",
			URL:      url,
			Response: &response,
		},
	)
	return response, errors.Wrap(err, "getting offline query status")
}

func (c *clientImpl) CancelOfflineQuery(ctx context.Context, offlineQueryId string) error {
	apiServerURL := c.config.GetAPIServer().Value
	offlineQueryClient := serverv1connect.NewOfflineQueryMetadataServiceClient(
		c.httpClient,
		apiServerURL,
		connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("x-chalk-server", "go-api")
				req.Header().Set("User-Agent", internal.UserAgent())
				return sendAuthenticatedUnary(ctx, req, next, c.tokenManager)
			}
		})),
	)
	_, err := offlineQueryClient.CancelAsyncOfflineQuery(ctx, connect.NewRequest(&serverv1.CancelAsyncOfflineQueryRequest{
		OfflineQueryId: offlineQueryId,
	}))
	return errors.Wrap(err, "canceling offline query")
}

func (c *clientImpl) GetDataset(ctx context.Context, revisionId string) (Dataset, error) {
	// Get the dataset URLs using the existing getDatasetUrls method
	// This also validates that the dataset exists and is ready
	_, err := c.getDatasetUrls(ctx, revisionId)
	if err != nil {
		return Dataset{}, errors.Wrap(err, "getting dataset urls")
	}

	// Create a dataset revision with the retrieved information
	revision := DatasetRevision{
		RevisionId: revisionId,
		Status:     QueryStatusSuccessful, // Since we got URLs, the dataset is complete
		client:     c,
	}

	// Create and return the dataset
	dataset := Dataset{
		IsFinished: true,
		Version:    1,
		Revisions:  []DatasetRevision{revision},
		client:     c,
	}

	return dataset, nil
}

func (c *clientImpl) ListDatasets(ctx context.Context, params ListDatasetsParams) (*GRPCListDatasetsResult, error) {
	res, err := c.datasetMetadataClient.ListDatasets(ctx, connect.NewRequest(&serverv1.ListDatasetsRequest{
		Cursor: ptr.OrNil(params.Cursor),
		Limit:  ptr.OrNil(params.Limit),
		//lint:ignore SA1019 this client's public API still exposes the deprecated field
		Search: ptr.OrNil(params.Search),
	}))
	if err != nil {
		return nil, errors.Wrap(err, "listing datasets")
	}
	return &GRPCListDatasetsResult{RawResponse: res.Msg}, nil
}

func newClientImpl(ctx context.Context, cfg *ClientConfig) (*clientImpl, error) {
	manager, err := config.NewManager(
		ctx,
		&config.ManagerInputs{
			APIServer:       cfg.ApiServer,
			JSONQueryServer: cfg.QueryServer,
			ClientId:        config.ClientId(cfg.ClientId),
			ClientSecret:    config.ClientSecret(cfg.ClientSecret),
			EnvironmentId:   cfg.EnvironmentId,
			ConfigDir:       cfg.ConfigDir,
		},
	)
	if err != nil {
		return nil, errors.Wrap(err, "error getting resolved config")
	}

	logger := cfg.Logger
	if logger == nil {
		logger = DefaultLeveledLogger
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	var resourceGroup *string
	if cfg.ResourceGroup != "" {
		resourceGroup = &cfg.ResourceGroup
	}

	var timeout *time.Duration
	if cfg.Timeout != 0 { // If unspecified (zero value)
		timeout = &cfg.Timeout
	}

	allocator := memory.DefaultAllocator
	if cfg.Allocator != nil {
		allocator = cfg.Allocator
	}

	tokenManager, err := auth.NewManager(
		ctx,
		&auth.Inputs{
			Token:                      cfg.JWT,
			AuthProvider:               cfg.AuthProvider,
			AuthProviderInvalidator:    cfg.AuthProviderInvalidator,
			HttpClient:                 httpClient,
			Config:                     manager,
			Timeout:                    timeout,
			SkipEnvironmentNameMapping: cfg.SkipEnvironmentNameMapping,
			SkipEngineMapping:          cfg.SkipEngineMapping,
		},
	)
	if err != nil {
		return nil, errors.Wrap(err, "creating token refresher")
	}

	apiServerURL := manager.GetAPIServer().Value
	authedInterceptor := func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			if timeout != nil {
				if _, deadlineSet := ctx.Deadline(); !deadlineSet {
					timeoutCtx, cancel := context.WithTimeout(ctx, *timeout)
					ctx = timeoutCtx
					defer cancel()
				}
			}
			req.Header().Set("x-chalk-server", "go-api")
			if cfg.Branch != "" {
				req.Header().Set("x-chalk-branch-id", cfg.Branch)
				req.Header().Set("x-chalk-deployment-type", "branch-grpc")
			}
			req.Header().Set("User-Agent", internal.UserAgent())
			return sendAuthenticatedUnary(ctx, req, next, tokenManager)
		}
	}

	datasetMetadataClient := serverv1connect.NewDatasetMetadataServiceClient(
		httpClient,
		apiServerURL,
		connect.WithInterceptors(connect.UnaryInterceptorFunc(authedInterceptor)),
	)
	customImageClient := sandboxv1connect.NewCustomImageServiceClient(
		httpClient,
		apiServerURL,
		connect.WithInterceptors(connect.UnaryInterceptorFunc(authedInterceptor)),
	)
	containerClient := containerv1connect.NewContainerServiceClient(
		httpClient,
		apiServerURL,
		connect.WithInterceptors(connect.UnaryInterceptorFunc(authedInterceptor)),
	)
	aggregateClient := aggregatev1connect.NewAggregateServiceClient(
		httpClient,
		apiServerURL,
		connect.WithInterceptors(connect.UnaryInterceptorFunc(authedInterceptor)),
		connect.WithGRPC(),
	)
	virtualMachineClient := directvmv1connect.NewDirectVmServiceClient(
		httpClient,
		apiServerURL,
		// Retry outside auth so every attempt carries a fresh token. Every RPC is
		// safe to repeat: a launch carries a request ID.
		connect.WithInterceptors(
			volumeRetryInterceptor(),
			connect.UnaryInterceptorFunc(authedInterceptor),
		),
	)

	return &clientImpl{
		Branch:                cfg.Branch,
		DeploymentTag:         cfg.DeploymentTag,
		QueryServer:           cfg.QueryServer,
		resourceGroup:         resourceGroup,
		timeout:               timeout,
		logger:                logger,
		httpClient:            httpClient,
		allocator:             allocator,
		config:                manager,
		tokenManager:          tokenManager,
		datasetMetadataClient: datasetMetadataClient,
		customImageClient:     customImageClient,
		containerClient:       containerClient,
		aggregateClient:       aggregateClient,
		virtualMachineClient:  virtualMachineClient,
	}, nil
}

// renameArrowTableColumns rebuilds an Arrow table with column names transformed by fn.
// Columns whose names are unchanged by fn are kept as-is.
func renameArrowTableColumns(t arrow.Table, fn func(string) string) arrow.Table {
	schema := t.Schema()
	fields := make([]arrow.Field, schema.NumFields())
	for i, f := range schema.Fields() {
		f.Name = fn(f.Name)
		fields[i] = f
	}
	meta := schema.Metadata()
	newSchema := arrow.NewSchema(fields, &meta)

	// Collect chunked columns and build records for NewTableFromRecords.
	reader := array.NewTableReader(t, t.NumRows())
	defer reader.Release()

	var records []arrow.RecordBatch
	for reader.Next() {
		rec := reader.RecordBatch()
		renamed := array.NewRecordBatch(newSchema, rec.Columns(), rec.NumRows())
		records = append(records, renamed)
	}
	if len(records) == 0 {
		return array.NewTableFromRecords(newSchema, nil)
	}
	result := array.NewTableFromRecords(newSchema, records)
	for _, r := range records {
		r.Release()
	}
	return result
}

func (c *clientImpl) DeleteFeatures(ctx context.Context, params DeleteFeaturesParams) (DeleteFeaturesResult, error) {
	// Feature deletion is not supported against branch deployments, matching chalkpy,
	// which raises rather than silently deleting from the mainline environment.
	if c.Branch != "" {
		return DeleteFeaturesResult{}, errors.Newf(
			"feature deletion is not supported for branch deployments - client is connected to branch %q", c.Branch,
		)
	}

	response := DeleteFeaturesResult{}
	err := c.sendRequest(
		ctx,
		&sendRequestParams{
			Method:   "DELETE",
			URL:      "v1/features/rows",
			Body:     deleteFeaturesRequest(params),
			Response: &response,
		},
	)
	return response, errors.Wrap(err, "sending delete features request")
}
