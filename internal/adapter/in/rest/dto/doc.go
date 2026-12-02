// Package dto holds the data transfer objects of the REST API: the JSON
// shapes of every request and response.
//
// They are the wire contract, kept apart from the domain so that the API
// changes only on purpose. The hub's handlers map between these and the use
// cases; the dolphin CLI decodes the same types, so both sides agree.
//
// This package depends only on the standard library. IDs are strings here;
// the handlers parse them.
package dto
