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
        string interval)
    {
        return await _http.GetFromJsonAsync<List<MessagesActivity>>(
                   $"api/Servers/{serverId}/analytics/messages?start={start:O}&end={end:O}&interval={interval}")
               ?? new List<MessagesActivity>();
    }
    
    
    public async Task<List<ChannelActivity>> GetChannelActivityAsync(string serverId,
        DateTime start,
        DateTime end)
    {
        var debug = await _http.GetFromJsonAsync<List<ChannelActivity>>(
                   $"api/Servers/{serverId}/analytics/channels?start={start:O}&end={end:O}")
               ?? new List<ChannelActivity>();
        return debug;
    }
}