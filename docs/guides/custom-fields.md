---
page_title: "Custom fields"
subcategory: ""
description: |-
  How to set, read and filter custom fields.
---

# Custom fields

Resources and data sources of objects that have custom fields in NetBox take a `custom_fields` map. The key is the name of the custom field, as you defined it in NetBox. The custom field has to exist and has to apply to that object type, otherwise NetBox refuses the request.

```hcl
resource "netbox_site" "example" {
  name = "example"

  custom_fields = {
    cost_center = "4711"
    reviewed    = "true"
    contacts    = jsonencode(["anna", "ben"])
  }
}
```

## Values are strings

Every value is a string, whatever the type of the custom field is.

| Type of the custom field | Write the value as                                                   |
| ------------------------ | -------------------------------------------------------------------- |
| Text, long text          | The text                                                             |
| URL                      | `"https://example.com"`                                              |
| Integer, decimal         | `"42"`, `"3.5"`                                                      |
| Boolean                  | `"true"` or `"false"`                                                |
| Date                     | `"2026-11-14"`                                                       |
| Date and time            | `"2026-11-14T08:30:00Z"`                                             |
| Selection                | The value of the choice (not its label)                              |
| Multiple selection       | `jsonencode(["a", "b"])`                                             |
| JSON                     | `jsonencode(...)`, also for a single text: `jsonencode("some text")` |
| Object                   | The ID                                                               |
| Multiple objects         | `jsonencode([1, 2])`, a list of IDs                                  |

The provider reads the definitions of the custom fields to send each value with the right type. The API token needs the view permission on custom fields (`extras.view_customfield`) for that.

A value that NetBox returns in another form is not a change when it means the same:

- JSON is compared by what it contains, not by its spacing or the order of its keys. The order of a list in a JSON field counts.
- The order of a multiple selection or of multiple objects does not count.
- Numbers are compared as numbers, so `"3.50"` is the same as `3.5`.
- A date and time is compared as a point in time, so the same moment in another time zone is no change.
- Spaces and line breaks at the start and end of a text, and Windows line breaks, do not count, because the NetBox web form changes them.

## Which fields Terraform manages

- Only the fields in your configuration are managed. A field in NetBox that is not in `custom_fields` is left alone, and no difference is shown for it.
- When you remove a field from `custom_fields`, it keeps its value in NetBox and is no longer managed. To clear a field, set it to `""`.
- When you do not write `custom_fields` at all, no field is changed. The state then holds the fields that have a value in NetBox, so you can read them.
- An empty string means the field is not set.
- `null` is the same as leaving the field out: it is not managed.

## Reading custom fields

Data sources return `custom_fields` as a map of field name to value. Only the fields that have a value are in it.

```hcl
data "netbox_site" "example" {
  slug = "example"
}

output "cost_center" {
  value = data.netbox_site.example.custom_fields["cost_center"]
}
```

## Finding objects by a custom field

Give `custom_fields` to a data source to filter. See [filtering data sources](filtering-data-sources).

## Defining custom fields

`netbox_custom_field` creates a custom field. Its `default` is written the same way as a value in `custom_fields`. NetBox does not change the type of a custom field. To change it, replace the resource, which deletes the values that objects have for the field.
