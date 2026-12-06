using System.Net.Http.Json;
using Frontend.Models;

namespace Frontend.Services;

public class AnalyticsService
{
    
    private readonly HttpClient _http;

    public AnalyticsService(HttpClient http)
    {
        _http = http;
    }
    
    public async Task<List<MessagesActivity>> GetMessagesActivityAsync(string serverId,
        DateTime start,
        DateTime end,
        string interval,
        string timeZoneId)
    {
        return await _http.GetFromJsonAsync<List<MessagesActivity>>(
                   $"api/Servers/{serverId}/analytics/messages?start={start:O}&end={end:O}&interval={interval}&timeZoneId={Uri.EscapeDataString(timeZoneId)}")
               ?? new List<MessagesActivity>();
    }
    
    
    public async Task<List<ActivityCount>> GetActivityBreakdownAsync(string serverId,
        DateTime start,
        DateTime end,
        bool groupByUser)
    {
        var resource = groupByUser ? "users" : "channels";
        return await _http.GetFromJsonAsync<List<ActivityCount>>(
                   $"api/Servers/{serverId}/analytics/{resource}?start={start:O}&end={end:O}")
               ?? new List<ActivityCount>();
    }
}
